package lureproto

import "github.com/Coff0xc/sahara/internal/model"

// ProtocolServices copies only the approved counters from a consistent
// listener snapshot. Never serialize Report here: it also describes the
// local status fixture. A closed or unknown listener set cannot report zero.
func (s *Server) ProtocolServices() []model.ProtocolService {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stop:
		return nil
	default:
	}
	services := model.EmptyProtocolServices()
	found := 0
	for i, slot := range services {
		p := s.stats[slot.Protocol]
		if p == nil {
			continue
		}
		found++
		catalog := slot.Protocol == "telnet" || slot.Protocol == "status"
		services[i] = model.ProtocolService{
			Protocol: slot.Protocol, Enabled: true, LoginRecords: !catalog, Catalog: catalog,
			Navigation: catalog && s.status.Schema == statusSchemaV2,

			Accepted: p.Accepted, Active: p.Active, Rejected: p.Rejected,
			Commands: p.Commands, Refused: p.Refused, Limited: p.Limited,
			Malformed: p.Malformed, TimedOut: p.TimedOut, IOErrors: p.IOErrors,
			Recorded: p.Recorded, Queued: p.Queued, RecordErrors: p.RecordErrors,
			Negotiations: p.Negotiations, Help: p.Help, Status: p.Status,
			List: p.List, Show: p.Show, Version: p.Version,
			Quit: p.Quit, Phase: p.Phase, Next: p.Next,
			Prev: p.Prev, Boundary: p.Boundary,
		}
	}
	if found != len(s.stats) {
		return nil
	}
	return services
}
