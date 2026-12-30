package app

import (
	"errors"
	"net/netip"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Extra routes can only share the declared, validated loopback listener.
// Never resolve a hostname, choose a spare port or start another listener.
func validateSwarmListener(cfg config.Config, address string) error {
	if cfg.SwarmSlots <= swarm.LegacyServices {
		return nil
	}
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !addr.Addr().IsLoopback() || int(addr.Port()) != cfg.HTTPPort || cfg.HTTPPort == 0 {
		return errors.New("expanded TRAP_SWARM_SLOTS requires a numeric loopback listener on TRAP_HTTP_PORT")
	}
	return nil
}
