package sensor

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"

	"github.com/Coff0xc/sahara/internal/localproto"
	"github.com/Coff0xc/sahara/internal/model"
)

type localModelUsage struct {
	enabled          atomic.Bool
	served, rejected atomic.Uint64
}

func (m *localModelUsage) record(served bool) {
	if served {
		m.served.Add(1)
	} else {
		m.rejected.Add(1)
	}
}

func (v *Runtime) localModels() []model.LocalModelHealth {
	rows := make([]model.LocalModelHealth, model.LocalModelCount)
	for i, name := range model.LocalModelNames() {
		m := &v.modelUsage[i]
		enabled := m.enabled.Load()
		if i >= model.LocalFiles {
			enabled = v.listening.Load()
		}
		rows[i] = model.LocalModelHealth{Protocol: name, Enabled: enabled}
		if enabled {
			rows[i].Served = m.served.Load()
			rows[i].Rejected = m.rejected.Load()
		}
	}
	return rows
}

// StartLocalModels opens all configured sockets before starting either
// service. Both servers bind to 127.0.0.1 regardless of the sensor address.
func (v *Runtime) StartLocalModels(parent context.Context, fail context.CancelFunc) (func(), error) {
	var dns net.PacketConn
	var pg net.Listener
	var err error
	if port := v.Config.LocalDNSPort; port != 0 {
		if dns, err = localproto.OpenDNS(port); err != nil {
			return nil, err
		}
	}
	if port := v.Config.LocalPostgresPort; port != 0 {
		if pg, err = localproto.OpenPostgres(port); err != nil {
			if dns != nil {
				_ = dns.Close()
			}
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	run := func(index int, serve func(func(bool)) error) {
		m := &v.modelUsage[index]
		m.enabled.Store(true)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer m.enabled.Store(false)
			if err := serve(m.record); err != nil && ctx.Err() == nil {
				slog.Error("local_model_stopped", "protocol", model.LocalModelNames()[index])
				fail()
			}
		}()
	}
	if dns != nil {
		run(model.LocalDNS, func(record func(bool)) error { return localproto.ServeObservedDNS(ctx, dns, record) })
	}
	if pg != nil {
		run(model.LocalPostgres, func(record func(bool)) error { return localproto.ServeObservedPostgres(ctx, pg, record) })
	}
	return func() { cancel(); wg.Wait() }, nil
}
