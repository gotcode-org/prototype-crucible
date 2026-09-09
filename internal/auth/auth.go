// Package auth handles API token generation, hashing, storage, and validation.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// prefix for all generated tokens — makes them easy to identify in config files
const tokenPrefix = "gr_"

// protectedMethods is the set of gRPC methods that require a valid token.
var protectedMethods = map[string]bool{
	"/runner.JobService/RunJob":         true,
	"/runner.JobService/CancelRun":      true,
	"/runner.JobService/CreateSchedule": true,
	"/runner.JobService/UpdateSchedule": true,
	"/runner.JobService/DeleteSchedule": true,
	"/runner.JobService/CreateToken":    true,
	"/runner.JobService/RevokeToken":    true,
	"/runner.JobService/ListTokens":     true,
}

// TokenStore is the interface the auth package uses to validate tokens.
// It is implemented by the store package to avoid circular imports.
type TokenStore interface {
	ValidateToken(ctx context.Context, tokenHash string) (bool, error)
	UpdateTokenLastUsed(ctx context.Context, tokenHash string) error
}

// GenerateToken creates a new random token with the "gr_" prefix.
// Returns (plaintext, sha256hex).
func GenerateToken() (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", fmt.Errorf("generating token entropy: %w", err)
	}
	plaintext := tokenPrefix + hex.EncodeToString(raw)
	hash := HashToken(plaintext)
	return plaintext, hash, nil
}

// HashToken returns the hex-encoded SHA-256 of the plaintext token.
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// ExtractBearerToken pulls the token from the gRPC incoming metadata.
// Expects: "authorization: Bearer <token>"
func ExtractBearerToken(ctx context.Context) (string, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return "", fmt.Errorf("no metadata in context")
	}
	vals := md.Get("authorization")
	if len(vals) == 0 {
		return "", fmt.Errorf("authorization header missing")
	}
	parts := strings.SplitN(vals[0], " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return "", fmt.Errorf("authorization header malformed (expected 'Bearer <token>')")
	}
	return parts[1], nil
}

// UnaryInterceptor returns a gRPC unary server interceptor that validates
// bearer tokens for protected methods. Open (read-only) methods pass through.
func UnaryInterceptor(store TokenStore) grpc.UnaryServerInterceptor {
	return func(
		ctx context.Context,
		req interface{},
		info *grpc.UnaryServerInfo,
		handler grpc.UnaryHandler,
	) (interface{}, error) {
		if !protectedMethods[info.FullMethod] {
			return handler(ctx, req)
		}
		if err := validate(ctx, store); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

// StreamInterceptor returns a gRPC stream server interceptor. Currently all
// streaming methods (WatchRun, StreamLogs) are open/read-only.
func StreamInterceptor(store TokenStore) grpc.StreamServerInterceptor {
	return func(
		srv interface{},
		ss grpc.ServerStream,
		info *grpc.StreamServerInfo,
		handler grpc.StreamHandler,
	) error {
		if !protectedMethods[info.FullMethod] {
			return handler(srv, ss)
		}
		if err := validate(ss.Context(), store); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}

func validate(ctx context.Context, store TokenStore) error {
	plaintext, err := ExtractBearerToken(ctx)
	if err != nil {
		return status.Errorf(codes.Unauthenticated, "missing or malformed token: %v", err)
	}
	hash := HashToken(plaintext)
	ok, err := store.ValidateToken(ctx, hash)
	if err != nil {
		return status.Errorf(codes.Internal, "token validation error: %v", err)
	}
	if !ok {
		return status.Error(codes.Unauthenticated, "invalid or revoked token")
	}
	// Best-effort last-used update (non-blocking)
	go func() {
		ctx2, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = store.UpdateTokenLastUsed(ctx2, hash)
	}()
	return nil
}
