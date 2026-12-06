package dedup

import (
	"testing"
	"time"
)

func TestStorePreventsCompletedDuplicateAndAllowsFailedRetry(t *testing.T) {
	store := New(time.Minute)
	if !store.Begin("m-1") {
		t.Fatal("first delivery should be accepted")
	}
	store.Commit("m-1")
	if store.Begin("m-1") {
		t.Fatal("completed duplicate should be rejected")
	}

	if !store.Begin("m-2") {
		t.Fatal("first delivery should be accepted")
	}
	store.Abort("m-2")
	if !store.Begin("m-2") {
		t.Fatal("aborted delivery should be accepted for retry")
	}
}
