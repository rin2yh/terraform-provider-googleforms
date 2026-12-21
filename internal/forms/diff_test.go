package forms

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	formsapi "google.golang.org/api/forms/v1"
)

// item builds an existing item whose IDs derive from its key.
func item(key string, t ItemType, title string, opts ...string) Item {
	it := Item{Key: key, ItemID: "id-" + key, Type: t, Title: title, Options: opts}
	if t != Section {
		it.QuestionID = "q-" + key
	}
	return it
}

func short(key, title string) Item { return item(key, ShortAnswer, title) }

// wireJSON returns the JSON the client library would send for v.
func wireJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return m
}

// wireIndex returns the index of loc, failing if it would not be sent.
func wireIndex(t *testing.T, loc *formsapi.Location) int {
	t.Helper()
	if loc == nil {
		t.Fatal("location is nil")
	}
	v, ok := wireJSON(t, loc)["index"]
	if !ok {
		t.Fatalf("location index %d is not sent", loc.Index)
	}
	return int(v.(float64))
}

// checkWireQuestion fails if a question's zero-valued booleans would be lost.
func checkWireQuestion(t *testing.T, it *formsapi.Item) {
	t.Helper()
	if it.QuestionItem == nil {
		return
	}
	q := wireJSON(t, it.QuestionItem.Question)
	if _, ok := q["required"]; !ok {
		t.Errorf("item %q: required is not sent", it.Title)
	}
	if tq, ok := q["textQuestion"].(map[string]any); ok {
		if _, ok := tq["paragraph"]; !ok {
			t.Errorf("item %q: textQuestion.paragraph is not sent", it.Title)
		}
	}
}

// apply simulates a batchUpdate: it applies reqs in order to f. Created items
// get fresh IDs and no key; kept items keep their key and IDs.
func apply(t *testing.T, f Form, reqs []*formsapi.Request) Form {
	t.Helper()
	f.Items = slices.Clone(f.Items)
	next := 0
	for n, r := range reqs {
		switch {
		case r.UpdateFormInfo != nil:
			u := r.UpdateFormInfo
			for m := range strings.SplitSeq(u.UpdateMask, ",") {
				switch m {
				case "title":
					f.Title = u.Info.Title
				case "description":
					f.Description = u.Info.Description
				default:
					t.Fatalf("req %d: unexpected info mask %q", n, m)
				}
			}
		case r.UpdateSettings != nil:
			if r.UpdateSettings.UpdateMask != "emailCollectionType" {
				t.Fatalf("req %d: unexpected settings mask %q", n, r.UpdateSettings.UpdateMask)
			}
			f.EmailCollectionType = r.UpdateSettings.Settings.EmailCollectionType
		case r.DeleteItem != nil:
			i := wireIndex(t, r.DeleteItem.Location)
			if i >= len(f.Items) {
				t.Fatalf("req %d: delete index %d out of range %d", n, i, len(f.Items))
			}
			f.Items = slices.Delete(f.Items, i, i+1)
		case r.CreateItem != nil:
			i := wireIndex(t, r.CreateItem.Location)
			if i > len(f.Items) {
				t.Fatalf("req %d: create index %d out of range %d", n, i, len(f.Items))
			}
			checkWireQuestion(t, r.CreateItem.Item)
			it, err := itemFromAPI(r.CreateItem.Item)
			if err != nil {
				t.Fatalf("req %d: %v", n, err)
			}
			if it.ItemID != "" || it.QuestionID != "" {
				t.Fatalf("req %d: create carries IDs %q/%q", n, it.ItemID, it.QuestionID)
			}
			next++
			it.ItemID = fmt.Sprintf("new-%d", next)
			if it.Type != Section {
				it.QuestionID = fmt.Sprintf("newq-%d", next)
			}
			f.Items = slices.Insert(f.Items, i, it)
		case r.MoveItem != nil:
			from := wireIndex(t, r.MoveItem.OriginalLocation)
			to := wireIndex(t, r.MoveItem.NewLocation)
			if from >= len(f.Items) || to >= len(f.Items) {
				t.Fatalf("req %d: move %d->%d out of range %d", n, from, to, len(f.Items))
			}
			it := f.Items[from]
			f.Items = slices.Delete(f.Items, from, from+1)
			f.Items = slices.Insert(f.Items, to, it)
		case r.UpdateItem != nil:
			u := r.UpdateItem
			i := wireIndex(t, u.Location)
			if i >= len(f.Items) {
				t.Fatalf("req %d: update index %d out of range %d", n, i, len(f.Items))
			}
			checkWireQuestion(t, u.Item)
			cur := &f.Items[i]
			upd, err := itemFromAPI(u.Item)
			if err != nil {
				t.Fatalf("req %d: %v", n, err)
			}
			if upd.ItemID != cur.ItemID || upd.QuestionID != cur.QuestionID {
				t.Fatalf("req %d: update IDs %q/%q do not match item at %d (%q/%q)",
					n, upd.ItemID, upd.QuestionID, i, cur.ItemID, cur.QuestionID)
			}
			if upd.Type != cur.Type {
				t.Fatalf("req %d: update changes type %s->%s", n, cur.Type, upd.Type)
			}
			for m := range strings.SplitSeq(u.UpdateMask, ",") {
				switch m {
				case maskTitle:
					cur.Title = upd.Title
				case maskDescription:
					cur.Description = upd.Description
				case maskRequired:
					cur.Required = upd.Required
				case maskOptions:
					cur.Options = upd.Options
				default:
					t.Fatalf("req %d: unexpected item mask %q", n, m)
				}
			}
		default:
			t.Fatalf("req %d: empty request", n)
		}
	}
	return f
}

// checkApplied fails unless got has desired's content and order, and every
// item that kept its identity sits where desired puts its key.
func checkApplied(t *testing.T, got, desired Form) {
	t.Helper()
	ignore := cmp.Options{
		cmpopts.IgnoreFields(Item{}, "Key", "ItemID", "QuestionID"),
		cmpopts.EquateEmpty(),
	}
	if d := cmp.Diff(desired, got, ignore); d != "" {
		t.Fatalf("applied form differs from desired (-want +got):\n%s", d)
	}
	for i, it := range got.Items {
		if it.Key != "" && it.Key != desired.Items[i].Key {
			t.Errorf("index %d: kept item %q where %q is desired", i, it.Key, desired.Items[i].Key)
		}
	}
}

func kinds(reqs []*formsapi.Request) []string {
	var out []string
	for _, r := range reqs {
		switch {
		case r.UpdateFormInfo != nil:
			out = append(out, "info")
		case r.UpdateSettings != nil:
			out = append(out, "settings")
		case r.DeleteItem != nil:
			out = append(out, fmt.Sprintf("delete@%d", r.DeleteItem.Location.Index))
		case r.CreateItem != nil:
			out = append(out, fmt.Sprintf("create@%d", r.CreateItem.Location.Index))
		case r.MoveItem != nil:
			out = append(out, fmt.Sprintf("move@%d->%d", r.MoveItem.OriginalLocation.Index, r.MoveItem.NewLocation.Index))
		case r.UpdateItem != nil:
			out = append(out, fmt.Sprintf("update@%d[%s]", r.UpdateItem.Location.Index, r.UpdateItem.UpdateMask))
		}
	}
	return out
}

func TestDiffApplies(t *testing.T) {
	a, b, c, d := short("a", "A"), short("b", "B"), short("c", "C"), short("d", "D")
	x := Item{Key: "x", Type: Paragraph, Title: "X"}
	base := Form{Title: "T", Description: "D", EmailCollectionType: "DO_NOT_COLLECT"}
	form := func(items ...Item) Form {
		f := base
		f.Items = items
		return f
	}
	retitled := func(it Item, title string) Item {
		it.Title = title
		return it
	}
	retyped := func(it Item, typ ItemType) Item {
		it.Type = typ
		return it
	}

	tests := []struct {
		name    string
		current Form
		desired Form
		want    []string
	}{
		{
			name:    "no change",
			current: form(a, b, c),
			desired: form(a, b, c),
			want:    nil,
		},
		{
			name:    "empty form",
			current: form(),
			desired: form(),
			want:    nil,
		},
		{
			name:    "append at end",
			current: form(a, b),
			desired: form(a, b, x),
			want:    []string{"create@2"},
		},
		{
			name:    "insert at head",
			current: form(a, b),
			desired: form(x, a, b),
			want:    []string{"create@0"},
		},
		{
			name:    "insert in middle",
			current: form(a, b, c),
			desired: form(a, x, b, c),
			want:    []string{"create@1"},
		},
		{
			name:    "create into empty form",
			current: form(),
			desired: form(a, x, b),
			want:    []string{"create@0", "create@1", "create@2"},
		},
		{
			name:    "delete one",
			current: form(a, b, c),
			desired: form(a, c),
			want:    []string{"delete@1"},
		},
		{
			name:    "delete several from the end first",
			current: form(a, b, c, d),
			desired: form(b),
			want:    []string{"delete@3", "delete@2", "delete@0"},
		},
		{
			name:    "delete all",
			current: form(a, b),
			desired: form(),
			want:    []string{"delete@1", "delete@0"},
		},
		{
			name:    "reverse",
			current: form(a, b, c, d),
			desired: form(d, c, b, a),
			want:    []string{"move@3->0", "move@3->1", "move@3->2"},
		},
		{
			name:    "swap",
			current: form(a, b),
			desired: form(b, a),
			want:    []string{"move@1->0"},
		},
		{
			name:    "type change recreates",
			current: form(a, b, c),
			desired: form(a, retyped(b, Paragraph), c),
			want:    []string{"delete@1", "create@1"},
		},
		{
			name:    "type change to choice recreates",
			current: form(a, b),
			desired: form(a, item("b", Radio, "B", "1", "2")),
			want:    []string{"delete@1", "create@1"},
		},
		{
			name:    "update uses final index",
			current: form(a, b, c),
			desired: form(x, c, retitled(a, "A2"), b),
			want:    []string{"create@0", "move@3->1", "update@2[title]"},
		},
		{
			name:    "mixed",
			current: form(a, b, c, d),
			desired: form(retitled(d, "D2"), x, retyped(a, Section), c),
			want: []string{
				"delete@1", "delete@0",
				"move@1->0", "create@1", "create@2",
				"update@0[title]",
			},
		},
		{
			name:    "info only",
			current: form(a),
			desired: Form{Title: "T2", Description: "D2", EmailCollectionType: "DO_NOT_COLLECT", Items: []Item{a}},
			want:    []string{"info"},
		},
		{
			name:    "settings only",
			current: form(a),
			desired: Form{Title: "T", Description: "D", EmailCollectionType: "VERIFIED", Items: []Item{a}},
			want:    []string{"settings"},
		},
		{
			name:    "info, settings and items",
			current: form(a),
			desired: Form{Title: "T2", Description: "D", EmailCollectionType: "VERIFIED", Items: []Item{a, x}},
			want:    []string{"info", "settings", "create@1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reqs, err := Diff(tt.current, tt.desired)
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if d := cmp.Diff(tt.want, kinds(reqs)); d != "" {
				t.Errorf("requests (-want +got):\n%s", d)
			}
			checkApplied(t, apply(t, tt.current, reqs), tt.desired)
		})
	}
}

func TestDiffRandom(t *testing.T) {
	types := []ItemType{ShortAnswer, Paragraph, Radio, Checkbox, Dropdown, Section}
	rng := rand.New(rand.NewPCG(1, 2))
	randItem := func(key string) Item {
		typ := types[rng.IntN(len(types))]
		it := item(key, typ, fmt.Sprintf("%s-%d", key, rng.IntN(3)))
		if rng.IntN(2) == 0 {
			it.Description = "desc"
		}
		if _, choice := choiceTypes[typ]; choice {
			it.Options = []string{"o1", "o2", "o3"}[:1+rng.IntN(3)]
		} else if typ != Section {
			it.Required = rng.IntN(2) == 0
		}
		return it
	}
	for n := range 500 {
		var cur []Item
		for i := range rng.IntN(7) {
			cur = append(cur, randItem(fmt.Sprintf("k%d", i)))
		}
		var des []Item
		for i := range rng.IntN(7) {
			des = append(des, randItem(fmt.Sprintf("k%d", i+rng.IntN(3))))
		}
		seen := map[string]bool{}
		des = slices.DeleteFunc(des, func(it Item) bool {
			dup := seen[it.Key]
			seen[it.Key] = true
			return dup
		})
		rng.Shuffle(len(des), func(i, j int) { des[i], des[j] = des[j], des[i] })
		current, desired := Form{Items: cur}, Form{Items: des}
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			reqs, err := Diff(current, desired)
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			checkApplied(t, apply(t, current, reqs), desired)
		})
	}
}

func TestDiffItemMasks(t *testing.T) {
	radio := item("r", Radio, "R", "1", "2")
	text := short("s", "S")
	sec := item("p", Section, "P")
	tests := []struct {
		name     string
		current  Item
		desired  func(Item) Item
		wantMask string
	}{
		{"title", text, func(i Item) Item { i.Title = "S2"; return i }, "title"},
		{"description", text, func(i Item) Item { i.Description = "d"; return i }, "description"},
		{"required", text, func(i Item) Item { i.Required = true; return i }, "questionItem.question.required"},
		{"options", radio, func(i Item) Item { i.Options = []string{"2", "1"}; return i }, "questionItem.question.choiceQuestion.options"},
		{
			"all",
			radio,
			func(i Item) Item {
				i.Title, i.Description, i.Required, i.Options = "R2", "d", true, []string{"3"}
				return i
			},
			"title,description,questionItem.question.required,questionItem.question.choiceQuestion.options",
		},
		{"section title", sec, func(i Item) Item { i.Title = "P2"; return i }, "title"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			current := Form{Items: []Item{tt.current}}
			desired := Form{Items: []Item{tt.desired(tt.current)}}
			reqs, err := Diff(current, desired)
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if len(reqs) != 1 || reqs[0].UpdateItem == nil {
				t.Fatalf("want one updateItem, got %v", kinds(reqs))
			}
			u := reqs[0].UpdateItem
			if u.UpdateMask != tt.wantMask {
				t.Errorf("mask = %q, want %q", u.UpdateMask, tt.wantMask)
			}
			if u.Item.ItemId != tt.current.ItemID {
				t.Errorf("itemId = %q, want %q", u.Item.ItemId, tt.current.ItemID)
			}
			if tt.current.Type != Section {
				if got := u.Item.QuestionItem.Question.QuestionId; got != tt.current.QuestionID {
					t.Errorf("questionId = %q, want %q", got, tt.current.QuestionID)
				}
			}
			if strings.Contains(tt.wantMask, maskOptions) {
				if got := u.Item.QuestionItem.Question.ChoiceQuestion.Type; got != "RADIO" {
					t.Errorf("choiceQuestion.type = %q, want RADIO", got)
				}
			}
		})
	}
}

func TestDiffInfoMask(t *testing.T) {
	cur := Form{Title: "T", Description: "D"}
	tests := []struct {
		name     string
		desired  Form
		wantMask string
	}{
		{"title", Form{Title: "T2", Description: "D"}, "title"},
		{"description", Form{Title: "T", Description: "D2"}, "description"},
		{"both", Form{Title: "T2", Description: "D2"}, "title,description"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reqs, err := Diff(cur, tt.desired)
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if len(reqs) != 1 || reqs[0].UpdateFormInfo == nil {
				t.Fatalf("want one updateFormInfo, got %v", kinds(reqs))
			}
			if got := reqs[0].UpdateFormInfo.UpdateMask; got != tt.wantMask {
				t.Errorf("mask = %q, want %q", got, tt.wantMask)
			}
		})
	}
}

func TestDiffSettingsUnmanaged(t *testing.T) {
	reqs, err := Diff(Form{EmailCollectionType: "VERIFIED"}, Form{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if len(reqs) != 0 {
		t.Errorf("empty desired emailCollectionType should not update settings, got %v", kinds(reqs))
	}
}

// TestDiffForceSendFields checks the JSON on the wire, since omitempty drops
// index 0, false booleans and cleared strings unless forced.
func TestDiffForceSendFields(t *testing.T) {
	cur := Form{
		Title:       "T",
		Description: "D",
		Items: []Item{
			func() Item { i := short("a", "A"); i.Required = true; i.Description = "old"; return i }(),
			short("b", "B"),
		},
	}
	des := Form{
		Title:       "T",
		Description: "",
		Items: []Item{
			{Key: "x", Type: ShortAnswer, Title: "X"},
			short("b", "B"),
			short("a", "A"),
		},
	}
	reqs, err := Diff(cur, des)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if d := cmp.Diff([]string{"info", "create@0", "move@2->1", "update@2[description,questionItem.question.required]"}, kinds(reqs)); d != "" {
		t.Fatalf("requests (-want +got):\n%s", d)
	}
	b, err := json.Marshal(reqs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		`"updateFormInfo":{"info":{"description":""},"updateMask":"description"}`,
		`"createItem":{"item":{"questionItem":{"question":{"required":false,"textQuestion":{"paragraph":false}}},"title":"X"},"location":{"index":0}}`,
		`"updateItem":{"item":{"description":"","itemId":"id-a","questionItem":{"question":{"questionId":"q-a","required":false,"textQuestion":{"paragraph":false}}},"title":"A"},"location":{"index":2},"updateMask":"description,questionItem.question.required"}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("JSON lacks %s\nfull JSON: %s", want, got)
		}
	}
}

func TestDiffMoveToIndexZero(t *testing.T) {
	reqs, err := Diff(Form{Items: []Item{short("a", "A"), short("b", "B")}},
		Form{Items: []Item{short("b", "B"), short("a", "A")}})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	b, err := json.Marshal(reqs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if want := `[{"moveItem":{"newLocation":{"index":0},"originalLocation":{"index":1}}}]`; string(b) != want {
		t.Errorf("JSON = %s, want %s", b, want)
	}
}

func TestDiffDeleteIndexZero(t *testing.T) {
	reqs, err := Diff(Form{Items: []Item{short("a", "A")}}, Form{})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	b, err := json.Marshal(reqs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if want := `[{"deleteItem":{"location":{"index":0}}}]`; string(b) != want {
		t.Errorf("JSON = %s, want %s", b, want)
	}
}

func TestDiffErrors(t *testing.T) {
	tests := []struct {
		name    string
		current Form
		desired Form
		wantErr string
	}{
		{
			name:    "invalid desired",
			desired: Form{Items: []Item{{Key: "a", Type: "bogus"}}},
			wantErr: "unknown type",
		},
		{
			name:    "current without key",
			current: Form{Items: []Item{{Type: ShortAnswer}}},
			wantErr: "has no key",
		},
		{
			name:    "current duplicate key",
			current: Form{Items: []Item{short("a", "A"), short("a", "A")}},
			wantErr: "duplicate key",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Diff(tt.current, tt.desired)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}
