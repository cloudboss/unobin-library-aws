package ssm

import (
	"context"
	"errors"
	"fmt"
	"time"

	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/cloudboss/unobin/pkg/runtime"
)

type associationClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func waitAssociation(ctx context.Context, timeout time.Duration, clock associationClock,
	refresh func(context.Context) (*ssmtypes.AssociationDescription, error),
) error {
	deadline := clock.now().Add(timeout)
	state := ""
	finish := func() error {
		if !clock.now().Before(deadline) {
			return fmt.Errorf("wait for association (last state %q): %w", state, context.DeadlineExceeded)
		}
		return context.Cause(ctx)
	}
	if context.Cause(ctx) != nil {
		return finish()
	}
	delay := 200 * time.Millisecond
	first, grace := true, true
	absent := 0
	for {
		if !first && !clock.now().Before(deadline) {
			if !grace {
				return finish()
			}
			grace = false
		}
		if !first {
			if err := clock.sleep(ctx, delay); err != nil {
				return finish()
			}
			if context.Cause(ctx) != nil {
				return finish()
			}
			delay = min(delay*2, 10*time.Second)
		}
		first = false
		request, cancel := context.WithTimeout(ctx, max(deadline.Sub(clock.now()), 0))
		d, err := refresh(request)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			return finish()
		}
		if err != nil {
			return err
		}
		if d == nil || d.Overview == nil {
			state = ""
			absent++
			if absent == 21 {
				return fmt.Errorf("association absent for 21 consecutive observations: %w", runtime.ErrNotFound)
			}
			continue
		}
		absent = 0
		state = awsStatus(d)
		if state == "Success" {
			return nil
		}
		if state == "Pending" {
			continue
		}
		if state == "Failed" && d.Overview.DetailedStatus != nil {
			return fmt.Errorf("association entered Failed: %s", *d.Overview.DetailedStatus)
		}
		return fmt.Errorf("unexpected association state %q", state)
	}
}

func awsStatus(d *ssmtypes.AssociationDescription) string {
	if d.Overview.Status == nil {
		return ""
	}
	return *d.Overview.Status
}

func realAssociationClock() associationClock {
	sleep := func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	return associationClock{now: time.Now, sleep: sleep}
}
