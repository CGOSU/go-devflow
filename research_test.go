package devflow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

type researchStub struct {
	prompt    func(context.Context) error
	reminders int
}

func (s *researchStub) Prompt(ctx context.Context, _ string, _ ...sdk.PromptOptions) error {
	return s.prompt(ctx)
}

func (s *researchStub) Steer(string, ...sdk.PromptImage) error {
	s.reminders++
	return nil
}

func TestResearchPromptDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		s := &researchStub{prompt: func(ctx context.Context) error {
			<-ctx.Done()
			return nil // SDK settles normally even after Abort.
		}}
		err := promptResearch(nil, s, "调查")
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "缩小") {
			t.Fatalf("deadline not reported: %v", err)
		}
		if elapsed := time.Since(start); elapsed != researchTimeout || s.reminders != 1 {
			t.Fatalf("elapsed=%v reminders=%d", elapsed, s.reminders)
		}
	})
}

func TestResearchPromptEarlyExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		s := &researchStub{prompt: func(ctx context.Context) error {
			close(done)
			<-ctx.Done()
			return nil
		}}
		if err := promptResearch(done, s, "调查"); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation not reported: %v", err)
		}
		if err := promptResearch(done, s, "已取消"); !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-cancelled session: %v", err)
		}
		for _, want := range []error{nil, errors.New("provider failed")} {
			s.prompt = func(context.Context) error { return want }
			if err := promptResearch(nil, s, "调查"); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		}
		time.Sleep(researchTimeout)
		if s.reminders != 0 {
			t.Fatal("steered a finished session")
		}
	})
}
