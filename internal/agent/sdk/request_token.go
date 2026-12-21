package sdk

import "context"

type requestTokenKey struct{}

// WithRequestToken associates a daemon request with provider execution events.
func WithRequestToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, requestTokenKey{}, token)
}

// RequestToken returns the daemon request token associated with ctx, if any.
func RequestToken(ctx context.Context) string {
	token, _ := ctx.Value(requestTokenKey{}).(string)
	return token
}
