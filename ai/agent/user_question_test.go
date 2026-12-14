package agent

import (
	"strings"
	"testing"
)

func TestUserQuestionRequestRoundTrip(t *testing.T) {
	requestID, ch := newUserQuestionRequest()
	if requestID == "" || ch == nil {
		t.Fatal("expected request ID and channel")
	}

	markdown := formatUserQuestionRequestMarkdown("Which environment should I use?", requestID, []string{"prod", "staging"})
	if markdown == "" {
		t.Fatal("expected markdown request")
	}
	if !strings.Contains(markdown, "ttyphoon://ai-user-question") {
		t.Fatalf("expected ttyphoon user-question link in markdown, got %q", markdown)
	}

	if err := ResolveUserQuestionRequest(requestID, "staging"); err != nil {
		t.Fatalf("ResolveUserQuestionRequest() returned error: %v", err)
	}

	select {
	case got := <-ch:
		if got != "staging" {
			t.Fatalf("got %q, want %q", got, "staging")
		}
	default:
		t.Fatal("expected decision to be delivered on channel")
	}
}

func TestContinuationChoicesUseUserQuestionLinks(t *testing.T) {
	requestID, _ := newUserQuestionRequest()
	markdown := formatUserQuestionRequestMarkdown(
		"The agent reached the maximum number of continuations (3). What should happen next?",
		requestID,
		[]string{"continue", "finish up"},
	)

	if !strings.Contains(markdown, "answer=continue") {
		t.Fatalf("continuation prompt missing continue choice: %q", markdown)
	}
	if !strings.Contains(markdown, "answer=finish+up") {
		t.Fatalf("continuation prompt missing finish up choice: %q", markdown)
	}
	if !strings.Contains(markdown, "mode=text") {
		t.Fatalf("continuation prompt missing write-in link: %q", markdown)
	}
	if strings.Count(markdown, "ttyphoon://ai-user-question") != 3 {
		t.Fatalf("continuation prompt has %d links, want 3: %q", strings.Count(markdown, "ttyphoon://ai-user-question"), markdown)
	}

	ResolveUserQuestionRequest(requestID, "continue")
}

func TestUserQuestionWithoutChoicesOffersWriteIn(t *testing.T) {
	requestID, _ := newUserQuestionRequest()
	markdown := formatUserQuestionRequestMarkdown("What should I name it?", requestID, nil)

	if !strings.Contains(markdown, "Write an answer...") || !strings.Contains(markdown, "mode=text") {
		t.Fatalf("question without choices is missing write-in link: %q", markdown)
	}
	if strings.Contains(markdown, "answer=answer") {
		t.Fatalf("question without choices contains a literal answer link: %q", markdown)
	}

	ResolveUserQuestionRequest(requestID, "test")
}

func TestResolveUserQuestionRequest_NoopWhenRequestAlreadyResolved(t *testing.T) {
	if err := ResolveUserQuestionRequest("missing-request-id", "staging"); err != nil {
		t.Fatalf("ResolveUserQuestionRequest() returned error for a stale request: %v", err)
	}
}
