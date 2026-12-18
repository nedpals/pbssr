// Package execution connects adapters to a runtime with two independent VM pools.
package execution

import "context"

// Token restricts branch configuration to adapters within this module.
type Token struct{}
type Group[T any] interface{ Branches(Token) [2]T }

type branchKey struct{ owner any }

// Select scopes the choice to one runtime and overrides inherited selections
// on nested calls, even when the nested call uses the first branch.
func Select(ctx context.Context, owner any, second bool) context.Context {
	if !second && Index(ctx, owner) == 0 {
		return ctx
	}
	return context.WithValue(ctx, branchKey{owner}, second)
}

func Index(ctx context.Context, owner any) int {
	if ctx.Value(branchKey{owner}) == true {
		return 1
	}
	return 0
}
