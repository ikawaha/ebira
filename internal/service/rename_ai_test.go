package service

import (
	"context"
	"testing"

	gennotes "github.com/ikawaha/ebira/gen/notes"
)

// AI clients rename notebooks of the collab kind only, keeping their IDs, and
// names of notebooks hidden from them do not block a name.
func TestRenameAiNotebook(t *testing.T) {
	ai := context.Background()
	person := AsPerson(ai)
	svc, _ := newTestService(t)
	shared, err := svc.CreateAiNotebook(ai, &gennotes.CreateAiNotebookPayload{Name: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	nb, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: shared.ID, Name: " 共有メモ "})
	if err != nil {
		t.Fatal(err)
	}
	if nb.ID != shared.ID || nb.Name != "共有メモ" {
		t.Errorf("renamed = %s %q, want %s %q", nb.ID, nb.Name, shared.ID, "共有メモ")
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: shared.ID, Name: "共有メモ"}); err != nil {
		t.Errorf("the same name again: %v", err)
	}

	sub, err := svc.CreateAiNotebook(ai, &gennotes.CreateAiNotebookPayload{Name: "sub", Parent: &shared.ID})
	if err != nil {
		t.Fatal(err)
	}
	if nb, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: sub.ID, Name: "child"}); err != nil || nb.Name != "child" {
		t.Errorf("a sub notebook = %+v, %v", nb, err)
	}
	// A sub notebook may take a name used at the top.
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: sub.ID, Name: "共有メモ"}); err != nil {
		t.Errorf("a name used in another parent: %v", err)
	}

	other, err := svc.CreateAiNotebook(ai, &gennotes.CreateAiNotebookPayload{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: other.ID, Name: "共有メモ"}); errorName(err) != "already_exists" {
		t.Errorf("a name in use: %v", err)
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: other.ID, Name: "Inbox"}); errorName(err) != "already_exists" {
		t.Errorf("the name of the inbox, a drop notebook listed for AI: %v", err)
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: other.ID, Name: "  "}); errorName(err) != "bad_request" {
		t.Errorf("an empty name: %v", err)
	}

	if _, err := svc.CreateNotebook(person, &gennotes.CreateNotebookPayload{Name: "work", Kind: "default"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: "work", Name: "mine"}); errorName(err) != "forbidden" {
		t.Errorf("a notebook of the default kind: %v", err)
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: "inbox", Name: "mine"}); errorName(err) != "forbidden" {
		t.Errorf("the inbox: %v", err)
	}
	diary, err := svc.CreateNotebook(person, &gennotes.CreateNotebookPayload{Name: "diary", Kind: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: diary.ID, Name: "mine"}); errorName(err) != "not_found" {
		t.Errorf("a private notebook: %v", err)
	}
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: "nothing", Name: "mine"}); errorName(err) != "not_found" {
		t.Errorf("a missing notebook: %v", err)
	}
	// The name of a private notebook does not block, nor tells it exists.
	if _, err := svc.RenameAiNotebook(ai, &gennotes.RenameAiNotebookPayload{ID: other.ID, Name: "diary"}); err != nil {
		t.Errorf("the name of a private notebook: %v", err)
	}
}
