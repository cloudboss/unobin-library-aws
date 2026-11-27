package ssm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudboss/unobin/pkg/runtime"
)

type documentClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func (c *documentClient) wait(ctx context.Context, name string, deleting bool) error {
	return documentWait(ctx, deleting, func(ctx context.Context) (string, string, error) {
		d, err := c.describe(ctx, name)
		if errors.Is(err, runtime.ErrNotFound) {
			return "", "", nil
		}
		if err != nil {
			return "", "", err
		}
		information := ""
		if d.StatusInformation != nil {
			information = *d.StatusInformation
		}
		return string(d.Status), information, nil
	}, documentClock{now: time.Now, sleep: func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}})
}

func documentWait(ctx context.Context, deleting bool,
	refresh func(context.Context) (string, string, error), clock documentClock,
) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	deadline := clock.now().Add(2 * time.Minute)
	delay := 200 * time.Millisecond
	first, grace := true, true
	absent := 0
	state := ""
	timeout := func(err error) error {
		if err == nil {
			err = context.DeadlineExceeded
		}
		return fmt.Errorf("wait for document (last state %q): %w", state, err)
	}
	for {
		if !clock.now().Before(deadline) {
			if !grace {
				return timeout(nil)
			}
			grace = false
		}
		if !first {
			if err := clock.sleep(ctx, delay); err != nil {
				if !clock.now().Before(deadline) {
					return timeout(nil)
				}
				return context.Cause(ctx)
			}
			if err := context.Cause(ctx); err != nil {
				if !clock.now().Before(deadline) {
					return timeout(nil)
				}
				return err
			}
			delay = min(delay*2, 10*time.Second)
		}
		first = false
		remaining := max(deadline.Sub(clock.now()), 0)
		requestCtx, cancel := context.WithTimeout(ctx, remaining)
		next, info, err := refresh(requestCtx)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			if !clock.now().Before(deadline) {
				return timeout(err)
			}
			return context.Cause(ctx)
		}
		if err != nil {
			return err
		}
		state = next
		if deleting {
			if state == "" {
				return nil
			}
			if state == "Deleting" {
				continue
			}
		} else {
			if state == "Active" {
				return nil
			}
			if state == "" {
				absent++
				if absent <= 20 {
					continue
				}
				return fmt.Errorf("document absent for 21 consecutive observations: %w", runtime.ErrNotFound)
			}
			absent = 0
			if state == "Creating" || state == "Updating" {
				continue
			}
		}
		if state == "Failed" && info != "" {
			return fmt.Errorf("document entered Failed: %s", info)
		}
		return fmt.Errorf("unexpected document state %q", state)
	}
}
