package app

import (
	"context"
	"errors"
	"time"

	"github.com/hellwand/tasmofleet/internal/config"
	"github.com/hellwand/tasmofleet/internal/hassupervisor"
	"github.com/hellwand/tasmofleet/internal/sysconfig"
)

// haBrokerEvery is how often Home Assistant is asked for its broker while that is the source in use: a new password
// there, or a broker app installed later, is picked up without anyone touching TasmoFleet. Only tests change it.
var haBrokerEvery = time.Minute

// haBroker is sysconfig.Options.HABroker: the broker the Supervisor offers its apps, nil outside a Home Assistant app.
func haBroker(cfg config.Config) func(context.Context) (sysconfig.MQTTParams, error) {
	if !cfg.HAProfile {
		return nil
	}
	c := hassupervisor.New(supervisorURL, cfg.SupervisorToken)
	return func(ctx context.Context) (sysconfig.MQTTParams, error) {
		m, err := c.MQTT(ctx)
		if errors.Is(err, hassupervisor.ErrNoMQTT) {
			return sysconfig.MQTTParams{}, sysconfig.ErrNoHABroker
		}
		if err != nil {
			return sysconfig.MQTTParams{}, err
		}
		u, err := config.JoinMQTTURL(config.Broker{Host: m.Host, Port: m.Port, TLS: m.SSL})
		if err != nil {
			return sysconfig.MQTTParams{}, err
		}
		return sysconfig.MQTTParams{URL: u, User: m.Username, Password: m.Password}, nil
	}
}

// followHABroker asks for the broker again and again while MQTT_SOURCE is homeassistant. A changed answer reconnects
// through followMQTT. Only a change of the outcome is logged, not every round.
func (a *runtime) followHABroker(ctx context.Context) {
	if !a.cfg.HAProfile {
		return
	}
	a.goBG("ha-broker", func() error {
		last := ""
		a.everyLive(ctx, func() time.Duration {
			if a.svc.Sys.Snapshot().MQTTSource == config.MQTTSourceHomeAssistant {
				return haBrokerEvery
			}
			return 0
		}, []string{"MQTT_SOURCE"}, false, func(ctx context.Context) {
			now := ""
			if err := a.svc.Sys.RefreshHABroker(ctx); err != nil {
				now = err.Error()
			}
			if ctx.Err() == nil && now != last {
				if now != "" {
					a.log.Warn("Home Assistant gave no broker", "err", now)
				} else {
					a.log.Info("Home Assistant gives its broker again")
				}
				last = now
			}
		})
		return nil
	})
}
