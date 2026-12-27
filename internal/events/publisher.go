package events

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

type Publisher struct {
	logger *slog.Logger
	bus    atomic.Pointer[Bus]
}

func NewPublisher(logger *slog.Logger) *Publisher { return &Publisher{logger: logger} }

func (p *Publisher) Run(ctx context.Context, url, name string) {
	for ctx.Err() == nil {
		bus, err := Connect(ctx, url, name, p.logger)
		if err == nil {
			p.bus.Store(bus)
			p.logger.Info("event bus connected")
			<-ctx.Done()
			p.bus.Store(nil)
			bus.Close()
			return
		}
		p.logger.Warn("event bus not ready, retrying", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (p *Publisher) Publish(ctx context.Context, subject string, ev Event) {
	if p == nil {
		return
	}
	bus := p.bus.Load()
	if bus == nil || !bus.Connected() {
		p.logger.Warn("event not published, bus unavailable", "subject", subject)
		return
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := bus.Publish(pctx, subject, ev); err != nil {
		p.logger.Error("event publish failed", "subject", subject, "error", err)
	}
}
