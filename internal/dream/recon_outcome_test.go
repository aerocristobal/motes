// SPDX-License-Identifier: MIT
package dream

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseReconciliationResponse_EmptyListIsNonNilEmpty(t *testing.T) {
	got, err := NewResponseParser().ParseReconciliationResponse(`{"visions":[]}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("expected non-nil empty slice, got %#v", got)
	}
}

func TestParseReconciliationResponse_MissingListIsError(t *testing.T) {
	for _, raw := range []string{`{"foo":1}`, `{"visions":null}`, `no json here`, `{"visions":`} {
		if _, err := NewResponseParser().ParseReconciliationResponse(raw); err == nil {
			t.Errorf("expected error for %q", raw)
		}
	}
}

func TestParseReconciliationResponse_AllEntriesInvalidIsError(t *testing.T) {
	raw := `{"visions":[{"type":"","rationale":"","source_motes":[]}]}`
	if _, err := NewResponseParser().ParseReconciliationResponse(raw); err == nil {
		t.Error("a list with no usable entries should be treated as unreadable")
	}
}

func TestResolveFinalVisions_EmptyVerdictQueuesNothing(t *testing.T) {
	got, err := resolveFinalVisions(makeDrafts(7, "medium"), reconAttempt{ran: true, response: `{"visions":[]}`}, NewResponseParser())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected no visions, got %d", len(got))
	}
}

func TestResolveFinalVisions_VerdictReplacesDrafts(t *testing.T) {
	raw := `{"visions":[{"type":"signal","rationale":"merged","source_motes":["a"],"severity":"high"}]}`
	got, err := resolveFinalVisions(makeDrafts(7, "medium"), reconAttempt{ran: true, response: raw}, NewResponseParser())
	if err != nil || len(got) != 1 || got[0].Rationale != "merged" {
		t.Errorf("expected the reconciler's single vision, got %v (err %v)", got, err)
	}
}

func TestResolveFinalVisions_InvokeErrorFallsBackToDrafts(t *testing.T) {
	drafts := makeDrafts(7, "medium")
	got, err := resolveFinalVisions(drafts, reconAttempt{ran: true, err: errors.New("boom")}, NewResponseParser())
	if err == nil {
		t.Error("expected the failure to be reported")
	}
	if !reflect.DeepEqual(got, drafts) {
		t.Errorf("expected all %d drafts, got %d", len(drafts), len(got))
	}
}

func TestResolveFinalVisions_ParseErrorFallsBackToDrafts(t *testing.T) {
	drafts := makeDrafts(7, "medium")
	got, err := resolveFinalVisions(drafts, reconAttempt{ran: true, response: "I could not decide."}, NewResponseParser())
	if err == nil {
		t.Error("expected the failure to be reported")
	}
	if !reflect.DeepEqual(got, drafts) {
		t.Errorf("expected all %d drafts, got %d", len(drafts), len(got))
	}
}

func TestResolveFinalVisions_SkippedReconKeepsDrafts(t *testing.T) {
	drafts := makeDrafts(7, "medium")
	got, err := resolveFinalVisions(drafts, reconAttempt{}, NewResponseParser())
	if err != nil {
		t.Fatalf("skipping is not a failure: %v", err)
	}
	if !reflect.DeepEqual(got, drafts) {
		t.Errorf("expected all %d drafts, got %d", len(drafts), len(got))
	}
}
