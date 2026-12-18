package jobs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func await(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not finish")
	}
}

func TestReservation(t *testing.T) {
	var slot Slot
	if _, ok := slot.Reserve(""); ok {
		t.Fatal("empty identifier accepted")
	}
	start, ok := slot.Reserve("prepare")
	if !ok {
		t.Fatal("failed to reserve idle slot")
	}
	if _, ok = slot.Reserve("other"); ok {
		t.Fatal("concurrent reservation")
	}
	if slot.Cancel("other") {
		t.Fatal("cancelled a different job")
	}
	if !slot.Cancel("prepare") {
		t.Fatal("cancelled submission lost")
	}
	stopped := make(chan struct{})
	release := make(chan struct{})
	start(func(ctx context.Context) {
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Error("cancel signal missing at startup")
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("job without hard deadline")
		}
		close(stopped)
		<-release
	})
	await(t, stopped)
	if next, ok := slot.Reserve("other"); ok {
		next(nil)
		t.Error("released before cleanup")
	}
	close(release)
	slot.Wait()
	if slot.Cancel("prepare") {
		t.Fatal("finished job accepted cancellation")
	}
	abandon, ok := slot.Reserve("other")
	if !ok {
		t.Fatal("slot not released")
	}
	abandon(nil)
	if !slot.Start("next", func(ctx context.Context) {
		if ctx.Err() != nil {
			t.Error("cancel propagated to a later job")
		}
	}) {
		t.Fatal("abandoned job held slot")
	}
	slot.Wait()
}

func TestExclusiveStartAndStop(t *testing.T) {
	var slot Slot
	var accepted atomic.Int32
	var concurrent sync.WaitGroup
	barrier := make(chan struct{})
	stopped := make(chan struct{})
	finish := make(chan struct{})
	for i := 0; i < 64; i++ {
		concurrent.Add(1)
		go func() {
			defer concurrent.Done()
			<-barrier
			if slot.Start(fmt.Sprintf("id_%d", i), func(ctx context.Context) {
				<-ctx.Done()
				close(stopped)
				<-finish
			}) {
				accepted.Add(1)
			}
		}()
	}
	close(barrier)
	concurrent.Wait()
	if got := accepted.Load(); got != 1 {
		t.Fatal("worker count", got)
	}
	closed := make(chan struct{})
	go func() { slot.Stop(); close(closed) }()
	await(t, stopped)
	select {
	case <-closed:
		t.Error("stop returned before worker exit")
	default:
	}
	close(finish)
	await(t, closed)
	slot.Stop()
	if slot.Start("late", func(context.Context) {}) {
		t.Fatal("slot restarted after Stop")
	}
}

// 已经放弃的旧回调即使再次到达，也不能释放新任务的槽位。
func TestDuplicateReservationCallback(t *testing.T) {
	var slot Slot
	first, _ := slot.Reserve("old")
	first(nil)
	second, ok := slot.Reserve("new")
	if !ok {
		t.Fatal("release failed")
	}
	first(nil)
	if !slot.Cancel("new") {
		t.Fatal("late callback released another job")
	}
	second(nil)
}
