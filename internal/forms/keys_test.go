package forms

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestAssignKeys(t *testing.T) {
	remote := []Item{
		{ItemID: "i1", Title: "one"},
		{ItemID: "i2", Title: "two"},
		{ItemID: "i3", Title: "three"},
	}
	prior := []Item{
		{Key: "first", ItemID: "i1"},
		{Key: "gone", ItemID: "i9"},
		{Key: "third", ItemID: "i3"},
		{Key: "pending"}, // not created yet: no ItemID
	}
	got := AssignKeys(remote, prior)
	want := []Item{
		{Key: "first", ItemID: "i1", Title: "one"},
		{Key: "i2", ItemID: "i2", Title: "two"},
		{Key: "third", ItemID: "i3", Title: "three"},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("AssignKeys (-want +got):\n%s", d)
	}
	if remote[0].Key != "" {
		t.Error("AssignKeys modified its input")
	}
}

func TestAssignKeysNoPrior(t *testing.T) {
	got := AssignKeys([]Item{{ItemID: "i1"}}, nil)
	if got[0].Key != "i1" {
		t.Errorf("key = %q, want i1", got[0].Key)
	}
}

func TestCarryIDs(t *testing.T) {
	prior := []Item{
		{Key: "a", ItemID: "ia", QuestionID: "qa", Type: ShortAnswer},
		{Key: "b", ItemID: "ib", QuestionID: "qb", Type: ShortAnswer},
		{Key: "s", ItemID: "is", Type: Section},
	}
	desired := []Item{
		{Key: "s", Type: Section, Title: "S"},
		{Key: "a", Type: ShortAnswer, Title: "A"},
		{Key: "b", Type: Paragraph, Title: "B"},                                 // type changed
		{Key: "n", Type: Radio, Title: "N", ItemID: "stale", QuestionID: "old"}, // new
	}
	got := CarryIDs(desired, prior)
	want := []Item{
		{Key: "s", Type: Section, Title: "S", ItemID: "is"},
		{Key: "a", Type: ShortAnswer, Title: "A", ItemID: "ia", QuestionID: "qa"},
		{Key: "b", Type: Paragraph, Title: "B"},
		{Key: "n", Type: Radio, Title: "N"},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("CarryIDs (-want +got):\n%s", d)
	}
	if desired[3].ItemID != "stale" {
		t.Error("CarryIDs modified its input")
	}
}

func TestValidate(t *testing.T) {
	ok := []Item{
		{Key: "a", Type: ShortAnswer, Title: "A", Required: true},
		{Key: "b", Type: Paragraph, Title: "B"},
		{Key: "c", Type: Radio, Title: "C", Options: []string{"x", "y"}},
		{Key: "d", Type: Checkbox, Title: "D", Options: []string{"x"}},
		{Key: "e", Type: Dropdown, Title: "E", Options: []string{"x"}},
		{Key: "f", Type: Section},
	}
	if err := Validate(ok); err != nil {
		t.Fatalf("Validate(valid) = %v", err)
	}
	if err := Validate(nil); err != nil {
		t.Fatalf("Validate(nil) = %v", err)
	}

	tests := []struct {
		name    string
		items   []Item
		wantErr string
	}{
		{"missing key", []Item{{Type: ShortAnswer}}, "key is required"},
		{"duplicate key", []Item{{Key: "a", Type: ShortAnswer}, {Key: "a", Type: Paragraph}}, "duplicate key"},
		{"unknown type", []Item{{Key: "a", Type: "grid"}}, "unknown type"},
		{"empty type", []Item{{Key: "a"}}, "unknown type"},
		{"radio without options", []Item{{Key: "a", Type: Radio}}, "at least one option"},
		{"checkbox without options", []Item{{Key: "a", Type: Checkbox}}, "at least one option"},
		{"dropdown without options", []Item{{Key: "a", Type: Dropdown}}, "at least one option"},
		{"duplicate option", []Item{{Key: "a", Type: Radio, Options: []string{"x", "x"}}}, "duplicate option"},
		{"empty option", []Item{{Key: "a", Type: Radio, Options: []string{""}}}, "must not be empty"},
		{"options on short answer", []Item{{Key: "a", Type: ShortAnswer, Options: []string{"x"}}}, "does not take options"},
		{"options on paragraph", []Item{{Key: "a", Type: Paragraph, Options: []string{"x"}}}, "does not take options"},
		{"options on section", []Item{{Key: "a", Type: Section, Options: []string{"x"}}}, "does not take options"},
		{"empty title on short answer", []Item{{Key: "a", Type: ShortAnswer}}, "title is required"},
		{"empty title on radio", []Item{{Key: "a", Type: Radio, Options: []string{"x"}}}, "title is required"},
		{"required section", []Item{{Key: "a", Type: Section, Required: true}}, "cannot be required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.items)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateReportsAll(t *testing.T) {
	err := Validate([]Item{
		{Key: "a", Type: Radio},
		{Key: "b", Type: Section, Required: true},
	})
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"at least one option", "cannot be required"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want containing %q", err, want)
		}
	}
}
