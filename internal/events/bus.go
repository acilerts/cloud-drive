package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const StreamName = "EVENTS"

var tracer = otel.Tracer("cloud-drive/events")

type Bus struct {
	nc     *nats.Conn
	js     jetstream.JetStream
	stream jetstream.Stream
	logger *slog.Logger
}

func Connect(ctx context.Context, url, name string, logger *slog.Logger) (*Bus, error) {
	nc, err := nats.Connect(url,
		nats.Name(name),
		nats.Timeout(3*time.Second),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			logger.Warn("nats disconnected", "error", err)
		}),
		nats.ReconnectHandler(func(*nats.Conn) {
			logger.Info("nats reconnected")
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream: %w", err)
	}
	stream, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:      StreamName,
		Subjects:  []string{"events.>"},
		Retention: jetstream.LimitsPolicy,
		Storage:   jetstream.FileStorage,
		MaxBytes:  1 << 30,
		Discard:   jetstream.DiscardOld,
	})
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("create stream: %w", err)
	}
	return &Bus{nc: nc, js: js, stream: stream, logger: logger}, nil
}

func (b *Bus) Close()          { b.nc.Close() }
func (b *Bus) Connected() bool { return b.nc.IsConnected() }

func (b *Bus) Publish(ctx context.Context, subject string, ev Event) error {
	ev.Stamp()
	data, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}

	ctx, span := tracer.Start(ctx, "publish "+subject,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			attribute.String("messaging.system", "nats"),
			attribute.String("messaging.destination.name", subject)))
	defer span.End()

	msg := &nats.Msg{Subject: subject, Data: data, Header: nats.Header{}}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(msg.Header))

	if _, err = b.js.PublishMsg(ctx, msg, jetstream.WithMsgID(ev.MetaID())); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "publish failed")
		return fmt.Errorf("publish %s: %w", subject, err)
	}
	return nil
}

type Handler func(ctx context.Context, subject string, data []byte) error

func redeliveryDelay(attempt uint64) time.Duration {
	d := time.Second
	for i := uint64(1); i < attempt && d < 30*time.Second; i++ {
		d *= 2
	}
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

func (b *Bus) Subscribe(ctx context.Context, durable string, subjects []string, h Handler) (func(), error) {
	cons, err := b.stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Durable:        durable,
		FilterSubjects: subjects,
		AckPolicy:      jetstream.AckExplicitPolicy,
		AckWait:        30 * time.Second,
		MaxDeliver:     10,
		DeliverPolicy:  jetstream.DeliverAllPolicy,
	})
	if err != nil {
		return nil, fmt.Errorf("create consumer %s: %w", durable, err)
	}
	cc, err := cons.Consume(func(msg jetstream.Msg) {
		pctx := otel.GetTextMapPropagator().Extract(context.Background(),
			propagation.HeaderCarrier(msg.Headers()))
		pctx, span := tracer.Start(pctx, "process "+msg.Subject(),
			trace.WithSpanKind(trace.SpanKindConsumer),
			trace.WithAttributes(
				attribute.String("messaging.system", "nats"),
				attribute.String("messaging.destination.name", msg.Subject()),
				attribute.String("messaging.consumer", durable)))
		defer span.End()

		mctx, cancel := context.WithTimeout(pctx, 20*time.Second)
		defer cancel()

		herr := h(mctx, msg.Subject(), msg.Data())
		switch {
		case herr == nil:
			_ = msg.Ack()
		case errors.Is(herr, ErrPermanent):
			span.RecordError(herr)
			span.SetStatus(codes.Error, "permanent error")
			b.logger.Error("event dropped (permanent error)",
				"consumer", durable, "subject", msg.Subject(), "error", herr)
			_ = msg.Term()
		default:
			span.RecordError(herr)
			span.SetStatus(codes.Error, "handling failed, will retry")
			attempt := uint64(1)
			if md, merr := msg.Metadata(); merr == nil {
				attempt = md.NumDelivered
			}
			delay := redeliveryDelay(attempt)
			b.logger.Warn("event handling failed, will retry",
				"consumer", durable, "subject", msg.Subject(),
				"attempt", attempt, "delay", delay.String(), "error", herr)
			_ = msg.NakWithDelay(delay)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("consume %s: %w", durable, err)
	}
	return cc.Stop, nil
}
