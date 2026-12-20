package redis

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/nedpals/playground/pbssr"
	goredis "github.com/redis/go-redis/v9"
)

func startReplayRedis(tb testing.TB) (goredis.UniversalClient, *Store) {
	tb.Helper()
	bin, err := exec.LookPath("redis-server")
	if err != nil {
		if _, statErr := os.Stat("/opt/homebrew/bin/redis-server"); statErr == nil {
			bin = "/opt/homebrew/bin/redis-server"
		} else if os.Getenv("PBSSR_REQUIRE_REDIS") == "1" {
			tb.Fatal("PBSSR_REQUIRE_REDIS=1 but redis-server not found on PATH")
		} else {
			tb.Skip("redis-server not found on PATH")
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	dir := tb.TempDir()
	cmd := exec.Command(bin,
		"--bind", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--save", "",
		"--appendonly", "no",
		"--dir", dir,
		"--loglevel", "warning",
	)
	if err := cmd.Start(); err != nil {
		tb.Fatalf("start redis-server: %v", err)
	}
	tb.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	client := goredis.NewUniversalClient(&goredis.UniversalOptions{
		Addrs: []string{fmt.Sprintf("127.0.0.1:%d", port)},
	})
	tb.Cleanup(func() { _ = client.Close() })
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(tb.Context(), 200*time.Millisecond)
		err := client.Ping(ctx).Err()
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			tb.Fatal("redis-server did not become ready")
		}
		time.Sleep(25 * time.Millisecond)
	}
	store, err := New(Config{Client: client})
	if err != nil {
		tb.Fatal(err)
	}
	return client, store
}

func replayCandidate(ch byte) string {
	var b [32]byte
	for i := range b {
		b[i] = ch
	}
	return string(b[:])
}

func TestScriptReplayDoesNotRestoreOldGenerations(t *testing.T) {
	client, store := startReplayRedis(t)
	ctx := t.Context()
	ttl := "60000"

	t.Run("namespace_rotation", func(t *testing.T) {
		namespace := "replay-ns"
		nsGenKey := store.nsGenKey(namespace)
		seqKey := store.seqKey(namespace)
		run := func(candidate string) {
			t.Helper()
			if err := rotateNamespaceScript.Run(ctx, client, []string{nsGenKey, seqKey}, candidate, ttl).Err(); err != nil {
				t.Fatal(err)
			}
		}
		run(replayCandidate('a'))
		first, err := client.Get(ctx, nsGenKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		run(replayCandidate('b'))
		newer, err := client.Get(ctx, nsGenKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		if newer == first {
			t.Fatalf("second rotation reused identifier %q", first)
		}
		// Replaying the first script invocation with identical args must not
		// restore the first identifier.
		run(replayCandidate('a'))
		afterReplay, err := client.Get(ctx, nsGenKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		if afterReplay == first || afterReplay == newer {
			t.Fatalf("replayed rotation restored or reused %q (newer %q)", afterReplay, newer)
		}
		if len(afterReplay) != 32 {
			t.Fatalf("unexpected generation identifier %q", afterReplay)
		}
	})

	t.Run("key_invalidation", func(t *testing.T) {
		namespace, scope, key := "replay-key", "scope-a", "GET|https://example.com|/x"
		keyGenKey := store.keyGenKey(namespace, key)
		entryKey := store.entryKey(namespace, scope, key)
		seqKey := store.seqKey(namespace)
		run := func(candidate string) {
			t.Helper()
			if err := invalidateKeyScript.Run(ctx, client, []string{keyGenKey, entryKey, seqKey}, candidate, ttl).Err(); err != nil {
				t.Fatal(err)
			}
		}
		run(replayCandidate('c'))
		first, err := client.Get(ctx, keyGenKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		run(replayCandidate('d'))
		newer, err := client.Get(ctx, keyGenKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		if newer == first {
			t.Fatalf("second invalidation reused identifier %q", first)
		}
		run(replayCandidate('c'))
		afterReplay, err := client.Get(ctx, keyGenKey).Result()
		if err != nil {
			t.Fatal(err)
		}
		if afterReplay == first || afterReplay == newer {
			t.Fatalf("replayed invalidation restored or reused %q (newer %q)", afterReplay, newer)
		}
	})

	t.Run("get_initialization_after_metadata_deletion", func(t *testing.T) {
		namespace, scope, key := "replay-get", "scope-a", "GET|https://example.com|/item"
		keys := []string{
			store.epochKey(namespace),
			store.nsGenKey(namespace),
			store.keyGenKey(namespace, key),
			store.entryKey(namespace, scope, key),
			store.seqKey(namespace),
		}
		args := []any{replayCandidate('1'), replayCandidate('2'), replayCandidate('3'), ttl, "1048576"}
		runGet := func() []any {
			t.Helper()
			reply, err := getScript.Run(ctx, client, keys, args...).Slice()
			if err != nil {
				t.Fatal(err)
			}
			if len(reply) != 5 {
				t.Fatalf("unexpected getScript reply length %d", len(reply))
			}
			return reply
		}
		firstReply := runGet()
		oldEpoch, oldNs, oldKgen := firstReply[0].(string), firstReply[1].(string), firstReply[2].(string)
		now := time.Now()
		rec := pbssr.CacheRecord{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Body:          []byte("old-response"),
			ContentLength: int64(len("old-response")),
			FreshUntil:    now.Add(time.Minute),
			StaleUntil:    now.Add(time.Minute),
		}
		payload, err := encodeRecord(rec, defaultMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		putKeys := keys[:4]
		out, err := putScript.Run(ctx, client, putKeys, oldEpoch, oldNs, oldKgen, payload, ttl, "").Int()
		if err != nil || out != 1 {
			t.Fatalf("seed put = %d err=%v", out, err)
		}

		// Replay the exact same Get script invocation after generation metadata
		// was deleted. It must derive new identifiers and not serve the old record.
		if err := client.Del(ctx, keys[0], keys[1], keys[2]).Err(); err != nil {
			t.Fatal(err)
		}
		replayReply := runGet()
		newEpoch, newNs, newKgen := replayReply[0].(string), replayReply[1].(string), replayReply[2].(string)
		if newEpoch == oldEpoch || newNs == oldNs || newKgen == oldKgen {
			t.Fatalf("replayed Get reused identifiers: old=%q/%q/%q new=%q/%q/%q",
				oldEpoch, oldNs, oldKgen, newEpoch, newNs, newKgen)
		}
		if state, ok := replayReply[3].(int64); !ok || state != 0 {
			t.Fatalf("replayed Get state = %v, want miss 0", replayReply[3])
		}
		out, err = putScript.Run(ctx, client, putKeys, oldEpoch, oldNs, oldKgen, payload, ttl, "").Int()
		if err != nil || out != 0 {
			t.Fatalf("stale token put after replay = %d err=%v, want 0", out, err)
		}
		out, err = putScript.Run(ctx, client, putKeys, newEpoch, newNs, newKgen, payload, ttl, "").Int()
		if err != nil || out != 1 {
			t.Fatalf("fresh token put after replay = %d err=%v, want 1", out, err)
		}
	})
}
