package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/netguard"
	"github.com/oleg-tkachuk/paladin/backend/internal/sinkkind"
)

// Every sink whose address a tenant names is refused one on the platform's
// own networks, before a connection is made.
func TestSinksDoNotReachInternalAddresses(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	var accepted atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = c.Close()
		}
	}()
	addr := ln.Addr().String()

	guard, err := netguard.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d := &Dispatcher{
		HTTPClient:  guard.HTTPClient(time.Second),
		NATS:        NewNatsConnPool(nil).WithGuard(guard),
		RabbitMQ:    NewRabbitMQConnPool(nil).WithGuard(guard),
		Kafka:       NewKafkaWriterPool(nil).WithGuard(guard),
		MaxAttempts: 1,
	}
	defer d.NATS.Close()
	defer d.RabbitMQ.Close()
	defer d.Kafka.Close()

	for kind, cfg := range map[string]map[string]any{
		sinkkind.HTTP:     {"url": "http://" + addr},
		sinkkind.NATS:     {"url": "nats://" + addr, "subject": "s"},
		sinkkind.RabbitMQ: {"url": "amqp://u:p@" + addr, "routing_key": "k"},
		sinkkind.Kafka:    {"brokers": addr, "topic": "t"},
	} {
		t.Run(kind, func(t *testing.T) {
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = d.DeliverOne(ctx, admindomain.EventSubscription{
				SubscriptionID: uuid.New(), TenantID: uuid.New(), SinkKind: kind, SinkConfig: raw,
			}, "test")
			if !errors.Is(err, netguard.ErrRefused) {
				t.Errorf("DeliverOne = %v, want %v", err, netguard.ErrRefused)
			}
		})
	}
	if n := accepted.Load(); n != 0 {
		t.Errorf("%d connections were made", n)
	}
}

// A batch resolves its Secret refs once, so one with refs never spans tenants.
func TestSinkGroupsKeepTenantsApart(t *testing.T) {
	kafkaA := kafkaTestSub(t, kafkaSinkConfig{Brokers: "b:9092", Topic: "ev", SASLPassword: "k8s:s/k"})
	kafkaB := kafkaA
	kafkaA.TenantID, kafkaB.TenantID = uuid.New(), uuid.New()
	a, _ := kafkaGroupTarget(kafkaA)
	b, _ := kafkaGroupTarget(kafkaB)
	if a == b {
		t.Error("two tenants share a Kafka batch")
	}

	natsA := natsSub(t, "nats", "nats://s:4222", "ev", "k8s:s/k")
	natsB := natsA
	natsA.TenantID, natsB.TenantID = uuid.New(), uuid.New()
	na, _ := natsGroupTarget(natsA)
	nb, _ := natsGroupTarget(natsB)
	if na == nb {
		t.Error("two tenants share a NATS batch")
	}
}
