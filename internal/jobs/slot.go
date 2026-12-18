// Package jobs 管理应用生命周期内唯一重作业。请求取消不影响已受理的任务。
package jobs

import (
	"context"
	"sync"
	"time"
)

// Slot 零值可用。作业回调负责回收所有外部资源后返回。
type Slot struct {
	mu     sync.Mutex
	id     string
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

// Reserve 占槽以便在短事务中登记。调用方必须调用返回的函数，传 nil 放弃。仅第一次调用生效。
func (s *Slot) Reserve(id string) (func(func(context.Context)), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "" || s.closed || s.id != "" {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	s.id, s.cancel, s.done = id, cancel, make(chan struct{})
	release := func() {
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.id = ""
		s.cancel = nil
		close(s.done)
	}
	var once sync.Once
	return func(run func(context.Context)) {
		once.Do(func() {
			if run == nil {
				release()
				return
			}
			go func() { defer release(); run(ctx) }()
		})
	}, true
}

// Start 尝试立即运行，忙时不排队。
func (s *Slot) Start(id string, run func(context.Context)) bool {
	start, ok := s.Reserve(id)
	if ok {
		start(run)
	}
	return ok
}

// Cancel 只通知匹配的作业，终态以数据库的条件写入为准。
func (s *Slot) Cancel(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.id != id || s.cancel == nil {
		return false
	}
	s.cancel()
	return true
}

// Wait 等待当前作业彻底释放。
func (s *Slot) Wait() {
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

// Stop 拒绝后续提交并等待回收。
func (s *Slot) Stop() {
	s.mu.Lock()
	s.closed = true
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.Wait()
}
