package sensor

import "context"

func (v *Runtime) ledgerScope(ctx context.Context) string {
	if !v.Config.SimFlowEnabled || v.Config.SimFlowPostgresFile == "" || v.Config.EnterpriseSite == "" {
		return ""
	}
	return v.simFlow.ScopeWitness(ctx, v.Config.NodeID)
}
