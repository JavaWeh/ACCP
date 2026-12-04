package controlplane

import (
	"testing"
	"time"
)

func woke(signal <-chan struct{}) bool {
	select {
	case <-signal:
		return true
	case <-time.After(50 * time.Millisecond):
		return false
	}
}

func TestFeedHubWakesOnlyMatchingProject(t *testing.T) {
	hub := newFeedHub()
	a, unsubscribeA := hub.subscribe("project_a")
	defer unsubscribeA()
	b, unsubscribeB := hub.subscribe("project_b")
	defer unsubscribeB()
	hub.publish("project_a")
	if !woke(a) {
		t.Fatal("project_a stream was not woken")
	}
	if woke(b) {
		t.Fatal("project_b stream was woken by another project's event")
	}
}

func TestFeedHubCoalescesAndNeverBlocks(t *testing.T) {
	hub := newFeedHub()
	signal, unsubscribe := hub.subscribe("project_a")
	defer unsubscribe()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			hub.publish("project_a")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publish blocked on a slow stream")
	}
	if !woke(signal) {
		t.Fatal("expected one pending wake")
	}
	if woke(signal) {
		t.Fatal("wakes were not coalesced")
	}
}

func TestFeedHubBroadcastAndUnsubscribe(t *testing.T) {
	hub := newFeedHub()
	a, unsubscribeA := hub.subscribe("project_a")
	b, unsubscribeB := hub.subscribe("project_b")
	defer unsubscribeB()
	hub.publish("")
	if !woke(a) || !woke(b) {
		t.Fatal("reconnect catch-up must wake every stream")
	}
	unsubscribeA()
	hub.publish("project_a")
	if woke(a) {
		t.Fatal("unsubscribed stream was woken")
	}
	hub.mu.Lock()
	_, leaked := hub.subs["project_a"]
	hub.mu.Unlock()
	if leaked {
		t.Fatal("empty project set was not removed")
	}
}
