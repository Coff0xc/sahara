package store

import "context"

type actorKey struct{}

// WithActor records only identities resolved by a trusted authentication
// boundary. Neither request headers nor user-supplied audit details set them.
func WithActor(ctx context.Context, id, role, reference string) context.Context {
	return context.WithValue(ctx, actorKey{}, auditActor{id, role, reference})
}

type auditActor struct{ ID, Role, Reference string }

func attributedDetails(ctx context.Context, detail map[string]any) map[string]any {
	actor, ok := ctx.Value(actorKey{}).(auditActor)
	if !ok {
		return detail
	}
	result := make(map[string]any, len(detail)+3)
	for k, v := range detail {
		result[k] = v
	}
	result["actor"] = actor.ID
	result["actor_role"] = actor.Role
	if actor.Reference != "" {
		result["actor_session"] = actor.Reference
	}
	return result
}
