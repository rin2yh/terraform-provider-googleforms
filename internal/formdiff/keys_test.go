package formdiff

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/rin2yh/terraform-provider-googleforms/internal/model"
)

func TestAssignKeys(t *testing.T) {
	remote := []model.Item{
		{ItemID: "i1", Title: "one"},
		{ItemID: "i2", Title: "two"},
		{ItemID: "i3", Title: "three"},
	}
	prior := []model.Item{
		{Key: "first", ItemID: "i1"},
		{Key: "gone", ItemID: "i9"},
		{Key: "third", ItemID: "i3"},
		{Key: "pending"}, // not created yet: no ItemID
	}
	got := AssignKeys(remote, prior)
	want := []model.Item{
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
	got := AssignKeys([]model.Item{{ItemID: "i1"}}, nil)
	if got[0].Key != "i1" {
		t.Errorf("key = %q, want i1", got[0].Key)
	}
}

func TestCarryIDs(t *testing.T) {
	prior := []model.Item{
		{Key: "a", ItemID: "ia", QuestionID: "qa", Type: model.ShortAnswer},
		{Key: "b", ItemID: "ib", QuestionID: "qb", Type: model.ShortAnswer},
		{Key: "s", ItemID: "is", Type: model.Section},
	}
	desired := []model.Item{
		{Key: "s", Type: model.Section, Title: "S"},
		{Key: "a", Type: model.ShortAnswer, Title: "A"},
		{Key: "b", Type: model.Paragraph, Title: "B"},                                 // type changed
		{Key: "n", Type: model.Radio, Title: "N", ItemID: "stale", QuestionID: "old"}, // new
	}
	got := CarryIDs(desired, prior)
	want := []model.Item{
		{Key: "s", Type: model.Section, Title: "S", ItemID: "is"},
		{Key: "a", Type: model.ShortAnswer, Title: "A", ItemID: "ia", QuestionID: "qa"},
		{Key: "b", Type: model.Paragraph, Title: "B"},
		{Key: "n", Type: model.Radio, Title: "N"},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("CarryIDs (-want +got):\n%s", d)
	}
	if desired[3].ItemID != "stale" {
		t.Error("CarryIDs modified its input")
	}
}

func TestValidate(t *testing.T) {
	ok := []model.Item{
		{Key: "a", Type: model.ShortAnswer, Title: "A", Required: true},
		{Key: "b", Type: model.Paragraph, Title: "B"},
		{Key: "c", Type: model.Radio, Title: "C", Options: []string{"x", "y"}},
		{Key: "d", Type: model.Checkbox, Title: "D", Options: []string{"x"}},
		{Key: "e", Type: model.Dropdown, Title: "E", Options: []string{"x"}},
		{Key: "f", Type: model.Section},
	}
	if err := Validate(ok); err != nil {
		t.Fatalf("Validate(valid) = %v", err)
	}
	if err := Validate(nil); err != nil {
		t.Fatalf("Validate(nil) = %v", err)
	}

	tests := []struct {
		name    string
		items   []model.Item
		wantErr string
	}{
		{"missing key", []model.Item{{Type: model.ShortAnswer}}, "key is required"},
		{"duplicate key", []model.Item{{Key: "a", Type: model.ShortAnswer}, {Key: "a", Type: model.Paragraph}}, "duplicate key"},
		{"unknown type", []model.Item{{Key: "a", Type: "grid"}}, "unknown type"},
		{"empty type", []model.Item{{Key: "a"}}, "unknown type"},
		{"radio without options", []model.Item{{Key: "a", Type: model.Radio}}, "at least one option"},
		{"checkbox without options", []model.Item{{Key: "a", Type: model.Checkbox}}, "at least one option"},
		{"dropdown without options", []model.Item{{Key: "a", Type: model.Dropdown}}, "at least one option"},
		{"duplicate option", []model.Item{{Key: "a", Type: model.Radio, Options: []string{"x", "x"}}}, "duplicate option"},
		{"empty option", []model.Item{{Key: "a", Type: model.Radio, Options: []string{""}}}, "must not be empty"},
		{"options on short answer", []model.Item{{Key: "a", Type: model.ShortAnswer, Options: []string{"x"}}}, "does not take options"},
		{"options on paragraph", []model.Item{{Key: "a", Type: model.Paragraph, Options: []string{"x"}}}, "does not take options"},
		{"options on section", []model.Item{{Key: "a", Type: model.Section, Options: []string{"x"}}}, "does not take options"},
		{"empty title on short answer", []model.Item{{Key: "a", Type: model.ShortAnswer}}, "title is required"},
		{"empty title on radio", []model.Item{{Key: "a", Type: model.Radio, Options: []string{"x"}}}, "title is required"},
		{"required section", []model.Item{{Key: "a", Type: model.Section, Required: true}}, "cannot be required"},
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
	err := Validate([]model.Item{
		{Key: "a", Type: model.Radio},
		{Key: "b", Type: model.Section, Required: true},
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
