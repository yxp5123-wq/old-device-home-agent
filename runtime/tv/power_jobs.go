package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"sync"
	"time"
)

type powerJob struct {
	Action  string `json:"action"`
	Done    bool   `json:"done"`
	Result  result `json:"result"`
	started time.Time
}

type powerJobs struct {
	mu        sync.Mutex
	jobs      map[string]powerJob
	operation chan struct{}
}

func newPowerJobs(operation chan struct{}) *powerJobs {
	return &powerJobs{jobs: make(map[string]powerJob), operation: operation}
}

func (p *powerJobs) get(id string) (powerJob, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	item, ok := p.jobs[id]
	return item, ok
}

func (p *powerJobs) start(request context.Context, action string, limit time.Duration,
	run func(context.Context, television, func()) result,
) result {
	select {
	case p.operation <- struct{}{}:
	default:
		return fail("busy", "电视工具正在执行另一条命令")
	}
	tv, err := settings()
	if err != nil {
		<-p.operation
		return fail("configuration_error", "夏普上的电视地址或身份配置有误")
	}
	return p.run(request, action, limit, func(ctx context.Context, sent func()) result {
		return run(ctx, tv, sent)
	})
}

// run owns the operation slot until verification finishes, even if the voice
// request has already received the dispatch receipt or lost its connection.
func (p *powerJobs) run(request context.Context, action string, limit time.Duration,
	work func(context.Context, func()) result,
) result {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		<-p.operation
		return fail("receipt_unavailable", "无法创建电视检查记录")
	}
	id := hex.EncodeToString(random[:])
	p.mu.Lock()
	for key, job := range p.jobs {
		if job.Done && time.Since(job.started) > 2*time.Minute {
			delete(p.jobs, key)
		}
	}
	if len(p.jobs) >= 64 {
		p.mu.Unlock()
		<-p.operation
		return fail("busy", "电视检查记录暂时已满")
	}
	p.jobs[id] = powerJob{Action: action, started: time.Now()}
	p.mu.Unlock()
	first := make(chan result, 1)
	go func() {
		defer func() { <-p.operation }()
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		// A canceled request may no longer start a fresh operation.
		if request.Err() != nil {
			p.finish(id, fail("canceled", "指令已取消"))
			return
		}
		var once sync.Once
		out := work(ctx, func() {
			once.Do(func() {
				log.Printf("tv_power_dispatch action=%s id=%s", action, id)
				first <- result{Outcome: "dispatched", Pending: id}
			})
		})
		p.finish(id, out)
		once.Do(func() { first <- out })
	}()
	select {
	case receipt := <-first:
		return receipt
	case <-request.Done():
		return fail("request_ended", "暂未确认电视指令是否已发出")
	}
}

func (p *powerJobs) finish(id string, r result) {
	p.mu.Lock()
	item := p.jobs[id]
	item.Done, item.Result = true, r
	p.jobs[id] = item
	p.mu.Unlock()
	log.Printf("tv_power_check action=%s id=%s outcome=%s verified=%t adb_offline=%t",
		item.Action, id, r.Outcome, r.Verified, r.ADBOffline)
}
