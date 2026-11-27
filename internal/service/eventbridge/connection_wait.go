package eventbridge

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
)

type connectionClient interface {
	CreateConnection(context.Context, *eventbridge.CreateConnectionInput,
		...func(*eventbridge.Options)) (*eventbridge.CreateConnectionOutput, error)
	DescribeConnection(context.Context, *eventbridge.DescribeConnectionInput,
		...func(*eventbridge.Options)) (*eventbridge.DescribeConnectionOutput, error)
	UpdateConnection(context.Context, *eventbridge.UpdateConnectionInput,
		...func(*eventbridge.Options)) (*eventbridge.UpdateConnectionOutput, error)
	DeleteConnection(context.Context, *eventbridge.DeleteConnectionInput,
		...func(*eventbridge.Options)) (*eventbridge.DeleteConnectionOutput, error)
}

type connectionClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func realConnectionClock() connectionClock {
	return connectionClock{now: time.Now, sleep: func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-timer.C:
			return nil
		}
	}}
}

type connectionTimeoutError struct {
	LastState string
	LastError error
}

func (e *connectionTimeoutError) Error() string {
	return fmt.Sprintf("connection wait timed out; last state %q: %v", e.LastState, e.LastError)
}

func (e *connectionTimeoutError) Unwrap() error { return e.LastError }

type connectionUnexpectedStateError struct {
	State     string
	LastError error
}

func (e *connectionUnexpectedStateError) Error() string {
	return fmt.Sprintf("unexpected connection state %q: %v", e.State, e.LastError)
}

func (e *connectionUnexpectedStateError) Unwrap() error { return e.LastError }

type connectionNotFoundError struct{}

func (*connectionNotFoundError) Error() string { return "connection not found after 21 checks" }

func waitConnection(ctx context.Context, client connectionClient, name, operation string,
	budget time.Duration, clock connectionClock) (*eventbridge.DescribeConnectionOutput, error) {
	deadline := clock.now().Add(budget)
	var last *eventbridge.DescribeConnectionOutput
	var state string
	var missing int
	var delay time.Duration
	first, grace := true, false
	timeout := func(lastError error) error {
		return fmt.Errorf("wait for connection %s %s: %w", name, operation,
			&connectionTimeoutError{LastState: state, LastError: lastError})
	}
	for {
		if !first && !clock.now().Before(deadline) {
			if grace {
				return nil, timeout(nil)
			}
			grace = true
		}
		first = false
		if err := context.Cause(ctx); err != nil {
			if !clock.now().Before(deadline) {
				return nil, timeout(nil)
			}
			return last, err
		}
		if delay > 0 {
			if err := clock.sleep(ctx, delay); err != nil {
				if !clock.now().Before(deadline) {
					return nil, timeout(nil)
				}
				return last, err
			}
			if err := context.Cause(ctx); err != nil {
				if !clock.now().Before(deadline) {
					return nil, timeout(nil)
				}
				return last, err
			}
		}
		remaining := max(deadline.Sub(clock.now()), 0)
		refreshCtx, cancel := context.WithTimeout(ctx, remaining)
		out, err := client.DescribeConnection(refreshCtx,
			&eventbridge.DescribeConnectionInput{Name: aws.String(name)})
		cancel()
		if isNotFound(err) {
			out, err = nil, nil
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				if !clock.now().Before(deadline) {
					return nil, timeout(err)
				}
				return nil, context.Cause(ctx)
			}
			return nil, err
		}
		last = out
		if out == nil {
			state = ""
			if operation == "delete" {
				return nil, nil
			}
			missing++
			if missing > 20 {
				return nil, &connectionNotFoundError{}
			}
		} else {
			missing = 0
			state = string(out.ConnectionState)
			if operation != "delete" &&
				(state == "AUTHORIZED" || state == "DEAUTHORIZED" || state == "ACTIVE") {
				return out, nil
			}
			pending := operation == "create" && (state == "CREATING" || state == "AUTHORIZING") ||
				operation == "update" &&
					(state == "UPDATING" || state == "AUTHORIZING" || state == "DEAUTHORIZING") ||
				operation == "delete" && state == "DELETING"
			if !pending {
				var reason error
				if text := aws.ToString(out.StateReason); text != "" {
					reason = errors.New(text)
				}
				return out, &connectionUnexpectedStateError{State: state, LastError: reason}
			}
		}
		if delay == 0 {
			delay = 200 * time.Millisecond
		} else {
			delay = min(delay*2, 10*time.Second)
		}
	}
}
