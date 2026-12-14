package ai

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/lmorg/ttyphoon/ai/agent/sessiondb"
)

func TestAIPromptOutcome(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "success", want: sessiondb.PromptStatusSuccess},
		{name: "failure", err: errors.New("provider failed"), want: sessiondb.PromptStatusFailed},
		{name: "timeout is failure", err: context.DeadlineExceeded, want: sessiondb.PromptStatusFailed},
		{name: "cancelled", err: context.Canceled, want: sessiondb.PromptStatusCancelled},
		{name: "wrapped cancellation", err: fmt.Errorf("provider stopped: %w", context.Canceled), want: sessiondb.PromptStatusCancelled},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := aiPromptOutcome(test.err); got != test.want {
				t.Fatalf("aiPromptOutcome(%v) = %q, want %q", test.err, got, test.want)
			}
		})
	}
}

func TestSessionInputVariableSelectsExistingOrCreatesUnnamedSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := "prompt-session-selection"
	first, err := sessiondb.CreateSession(workspace, "Shared name", 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessiondb.AppendActiveSessionEntry(workspace, "Earlier question", "", "", "Earlier answer"); err != nil {
		t.Fatal(err)
	}
	second, err := sessiondb.CreateSession(workspace, "Shared name", 24)
	if err != nil {
		t.Fatal(err)
	}

	definition, err := sessionInputVariable(workspace)
	if err != nil {
		t.Fatal(err)
	}
	firstLabel := fmt.Sprintf("Shared name (#%d)", first.ActiveSessionID)
	secondLabel := fmt.Sprintf("Shared name (#%d)", second.ActiveSessionID)
	if definition.Default != secondLabel ||
		!slices.Equal(definition.Options, []string{secondLabel, "-", newSessionOption, "-", firstLabel}) {
		t.Fatalf("unexpected session selector: %+v", definition)
	}

	err = applySessionInputVariable(workspace, definition, map[string]any{sessionVariableName: firstLabel})
	if err != nil {
		t.Fatal(err)
	}
	active, err := sessiondb.ActiveSessionID(workspace)
	if err != nil || active != first.ActiveSessionID {
		t.Fatalf("active session = %d, err = %v; want %d", active, err, first.ActiveSessionID)
	}
	history, err := sessiondb.ActiveSessionEntries(workspace, 24)
	if err != nil || len(history) != 1 || history[0].Prompt != "Earlier question" {
		t.Fatalf("selected session history = %+v, err = %v", history, err)
	}

	if err := applySessionInputVariable(workspace, definition, map[string]any{sessionVariableName: newSessionOption}); err != nil {
		t.Fatal(err)
	}
	created, err := sessiondb.ActiveSessionID(workspace)
	if err != nil || created == first.ActiveSessionID || created == second.ActiveSessionID {
		t.Fatalf("new active session = %d, err = %v", created, err)
	}
	if _, _, err := sessiondb.AppendActiveSessionEntry(workspace, "Summarize this project", "", "", "Done"); err != nil {
		t.Fatal(err)
	}
	state, err := sessiondb.GetFrontendState(workspace, 24)
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range state.Sessions {
		if session.TableID == created {
			if session.Summary != "Summarize this project" {
				t.Fatalf("new session summary = %q", session.Summary)
			}
			return
		}
	}
	t.Fatal("new session not in session list")
}

func TestSessionInputVariableSeparatesAndOrdersSessions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := "prompt-session-order"
	first, err := sessiondb.CreateSession(workspace, "First", 24)
	if err != nil {
		t.Fatal(err)
	}
	single, err := sessionInputVariable(workspace)
	if err != nil {
		t.Fatal(err)
	}
	firstLabel := fmt.Sprintf("First (#%d)", first.ActiveSessionID)
	if !slices.Equal(single.Options, []string{firstLabel, "-", newSessionOption}) {
		t.Fatalf("single session options = %v", single.Options)
	}

	second, err := sessiondb.CreateSession(workspace, "Second", 24)
	if err != nil {
		t.Fatal(err)
	}
	third, err := sessiondb.CreateSession(workspace, "Third", 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessiondb.SetActiveSession(workspace, second.ActiveSessionID, 24); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessiondb.AppendActiveSessionEntry(workspace, "Update second", "", "", "Done"); err != nil {
		t.Fatal(err)
	}
	if _, err := sessiondb.SetActiveSession(workspace, first.ActiveSessionID, 24); err != nil {
		t.Fatal(err)
	}
	definition, err := sessionInputVariable(workspace)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		firstLabel, "-", newSessionOption, "-",
		fmt.Sprintf("Second (#%d)", second.ActiveSessionID),
		fmt.Sprintf("Third (#%d)", third.ActiveSessionID),
	}
	if !slices.Equal(definition.Options, want) {
		t.Fatalf("session options = %v, want %v", definition.Options, want)
	}
	if err := applySessionInputVariable(workspace, definition, map[string]any{sessionVariableName: "-"}); err == nil {
		t.Fatal("expected separator selection to fail")
	}
}

func TestSessionInputVariableRejectsStaleAndRunningSessionSwitches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := "prompt-session-errors"
	first, err := sessiondb.CreateSession(workspace, "First", 24)
	if err != nil {
		t.Fatal(err)
	}
	second, err := sessiondb.CreateSession(workspace, "Second", 24)
	if err != nil {
		t.Fatal(err)
	}
	definition, err := sessionInputVariable(workspace)
	if err != nil {
		t.Fatal(err)
	}
	firstLabel := fmt.Sprintf("First (#%d)", first.ActiveSessionID)
	if err := applySessionInputVariable(workspace, definition, map[string]any{sessionVariableName: "unknown"}); err == nil {
		t.Fatal("expected invalid selection to fail")
	}

	ctx := sessiondb.SessionLogContext{Workspace: workspace, Query: "running"}
	sessiondb.WriteToSessionLog(ctx, sessiondb.SESSION_LOG_START_JOB, "")
	t.Cleanup(func() { sessiondb.WriteToSessionLog(ctx, sessiondb.SESSION_LOG_FINISH_JOB, "") })
	for _, selection := range []string{firstLabel, newSessionOption} {
		if err := applySessionInputVariable(workspace, definition, map[string]any{sessionVariableName: selection}); err == nil {
			t.Fatalf("expected selection %q during a run to fail", selection)
		}
	}
	active, err := sessiondb.ActiveSessionID(workspace)
	if err != nil || active != second.ActiveSessionID {
		t.Fatalf("active session = %d, err = %v; want %d", active, err, second.ActiveSessionID)
	}
	sessiondb.WriteToSessionLog(ctx, sessiondb.SESSION_LOG_FINISH_JOB, "")
	if _, err := sessiondb.DeleteSession(workspace, first.ActiveSessionID, 24); err != nil {
		t.Fatal(err)
	}
	if err := applySessionInputVariable(workspace, definition, map[string]any{sessionVariableName: firstLabel}); err == nil {
		t.Fatal("expected a deleted session selection to fail")
	}
}
