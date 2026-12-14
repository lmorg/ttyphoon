package mcp_client

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestOAuthCallbackCancellationReleasesListenerForRetry(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	redirect := "http://" + listener.Addr().String() + "/callback"
	listener.Close()
	for range 3 {
		server, err := StartOAuthCallbackServer(redirect)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, waitErr := server.WaitContext(ctx)
		server.Close()
		if !errors.Is(waitErr, context.Canceled) {
			t.Fatalf("callback cancellation returned %v", waitErr)
		}
	}
}

func TestCustomOAuthCallbackAcceptsMatchingState(t *testing.T) {
	callback, err := startCustomTTYphoonCallback("current")
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Close()

	err = HandleExternalOAuthCallback("ttyphoon://oauth/callback?code=fixture-code&state=current&iss=https%3A%2F%2Fissuer.example")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, err := callback.WaitContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Code != "fixture-code" || result.State != "current" || result.Iss != "https://issuer.example" {
		t.Fatalf("custom callback = %+v", result)
	}
}

func TestCustomOAuthCallbackRejectsOldState(t *testing.T) {
	callback, err := startCustomTTYphoonCallback("current")
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Close()

	err = HandleExternalOAuthCallback("ttyphoon://oauth/callback?code=old-code&state=old")
	if err == nil {
		t.Fatal("stale custom callback was accepted")
	}
}

func TestCustomOAuthCallbackProviderDenial(t *testing.T) {
	callback, err := startCustomTTYphoonCallback("current")
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Close()

	err = HandleExternalOAuthCallback("ttyphoon://oauth/callback?state=current&error=access_denied")
	if err == nil {
		t.Fatal("provider denial was accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, waitErr := callback.WaitContext(ctx); waitErr == nil || !strings.Contains(waitErr.Error(), "access_denied") {
		t.Fatalf("provider denial wait returned %v", waitErr)
	}
}

func TestCustomOAuthCallbackPendingForFreshLaunch(t *testing.T) {
	err := HandleExternalOAuthCallback("ttyphoon://oauth/callback?code=fixture-code&state=pending")
	if err != nil {
		t.Fatal(err)
	}
	callback, err := startCustomTTYphoonCallback("pending")
	if err != nil {
		t.Fatal(err)
	}
	defer callback.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result, err := callback.WaitContext(ctx)
	if err != nil || result.Code != "fixture-code" {
		t.Fatalf("pending custom callback = %+v, %v", result, err)
	}
}
