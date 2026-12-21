package forms

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	formsapi "google.golang.org/api/forms/v1"
)

func textQ(id string, required, paragraph bool) *formsapi.QuestionItem {
	return &formsapi.QuestionItem{Question: &formsapi.Question{
		QuestionId:   id,
		Required:     required,
		TextQuestion: &formsapi.TextQuestion{Paragraph: paragraph},
	}}
}

func choiceQ(id, typ string, opts ...string) *formsapi.QuestionItem {
	cq := &formsapi.ChoiceQuestion{Type: typ}
	for _, o := range opts {
		cq.Options = append(cq.Options, &formsapi.Option{Value: o})
	}
	return &formsapi.QuestionItem{Question: &formsapi.Question{QuestionId: id, ChoiceQuestion: cq}}
}

func TestFromAPI(t *testing.T) {
	in := &formsapi.Form{
		FormId:       "f1",
		RevisionId:   "r1",
		ResponderUri: "https://example.com/f1",
		Info:         &formsapi.Info{Title: "T", Description: "D", DocumentTitle: "Doc"},
		Settings:     &formsapi.FormSettings{EmailCollectionType: "VERIFIED"},
		PublishSettings: &formsapi.PublishSettings{PublishState: &formsapi.PublishState{
			IsPublished: true, IsAcceptingResponses: false,
		}},
		Items: []*formsapi.Item{
			{ItemId: "i1", Title: "short", Description: "d1", QuestionItem: textQ("q1", true, false)},
			{ItemId: "i2", Title: "para", QuestionItem: textQ("q2", false, true)},
			{ItemId: "i3", Title: "radio", QuestionItem: choiceQ("q3", "RADIO", "a", "b")},
			{ItemId: "i4", Title: "check", QuestionItem: choiceQ("q4", "CHECKBOX", "a")},
			{ItemId: "i5", Title: "drop", QuestionItem: choiceQ("q5", "DROP_DOWN", "a")},
			{ItemId: "i6", Title: "sec", Description: "sd", PageBreakItem: &formsapi.PageBreakItem{}},
		},
	}
	got, err := FromAPI(in)
	if err != nil {
		t.Fatalf("FromAPI: %v", err)
	}
	want := Form{
		ID:                  "f1",
		Title:               "T",
		Description:         "D",
		DocumentTitle:       "Doc",
		EmailCollectionType: "VERIFIED",
		RevisionID:          "r1",
		ResponderURI:        "https://example.com/f1",
		Published:           true,
		Items: []Item{
			{ItemID: "i1", QuestionID: "q1", Type: ShortAnswer, Title: "short", Description: "d1", Required: true},
			{ItemID: "i2", QuestionID: "q2", Type: Paragraph, Title: "para"},
			{ItemID: "i3", QuestionID: "q3", Type: Radio, Title: "radio", Options: []string{"a", "b"}},
			{ItemID: "i4", QuestionID: "q4", Type: Checkbox, Title: "check", Options: []string{"a"}},
			{ItemID: "i5", QuestionID: "q5", Type: Dropdown, Title: "drop", Options: []string{"a"}},
			{ItemID: "i6", Type: Section, Title: "sec", Description: "sd"},
		},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("FromAPI (-want +got):\n%s", d)
	}
}

func TestFromAPIPublish(t *testing.T) {
	tests := []struct {
		name                            string
		ps                              *formsapi.PublishSettings
		published, accepting, legacyPub bool
	}{
		{"legacy", nil, true, false, true},
		{"published and accepting", &formsapi.PublishSettings{PublishState: &formsapi.PublishState{IsPublished: true, IsAcceptingResponses: true}}, true, true, false},
		{"unpublished", &formsapi.PublishSettings{PublishState: &formsapi.PublishState{}}, false, false, false},
		{"no publish state", &formsapi.PublishSettings{}, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromAPI(&formsapi.Form{PublishSettings: tt.ps})
			if err != nil {
				t.Fatalf("FromAPI: %v", err)
			}
			if got.Published != tt.published || got.AcceptingResponses != tt.accepting || got.LegacyPublish != tt.legacyPub {
				t.Errorf("published=%v accepting=%v legacy=%v, want %v %v %v",
					got.Published, got.AcceptingResponses, got.LegacyPublish, tt.published, tt.accepting, tt.legacyPub)
			}
		})
	}
}

func TestFromAPIUnsupported(t *testing.T) {
	q := func(mod func(*formsapi.Question)) *formsapi.QuestionItem {
		qi := textQ("q", false, false)
		mod(qi.Question)
		return qi
	}
	tests := []struct {
		name string
		item *formsapi.Item
	}{
		{"nil item", nil},
		{"image item", &formsapi.Item{ImageItem: &formsapi.ImageItem{}}},
		{"video item", &formsapi.Item{VideoItem: &formsapi.VideoItem{}}},
		{"text item", &formsapi.Item{TextItem: &formsapi.TextItem{}}},
		{"grid", &formsapi.Item{QuestionGroupItem: &formsapi.QuestionGroupItem{}}},
		{"question without body", &formsapi.Item{QuestionItem: &formsapi.QuestionItem{}}},
		{"scale", &formsapi.Item{QuestionItem: &formsapi.QuestionItem{Question: &formsapi.Question{ScaleQuestion: &formsapi.ScaleQuestion{}}}}},
		{"date", &formsapi.Item{QuestionItem: &formsapi.QuestionItem{Question: &formsapi.Question{DateQuestion: &formsapi.DateQuestion{}}}}},
		{"unknown choice type", &formsapi.Item{QuestionItem: choiceQ("q", "WHATEVER", "a")}},
		{"question image", &formsapi.Item{QuestionItem: &formsapi.QuestionItem{Image: &formsapi.Image{}, Question: textQ("q", false, false).Question}}},
		{"grading", &formsapi.Item{QuestionItem: q(func(q *formsapi.Question) { q.Grading = &formsapi.Grading{} })}},
		{"other option", &formsapi.Item{QuestionItem: func() *formsapi.QuestionItem {
			qi := choiceQ("q", "RADIO", "a")
			qi.Question.ChoiceQuestion.Options = append(qi.Question.ChoiceQuestion.Options, &formsapi.Option{IsOther: true})
			return qi
		}()}},
		{"go-to option", &formsapi.Item{QuestionItem: func() *formsapi.QuestionItem {
			qi := choiceQ("q", "RADIO", "a")
			qi.Question.ChoiceQuestion.Options[0].GoToAction = "SUBMIT_FORM"
			return qi
		}()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := FromAPI(&formsapi.Form{Items: []*formsapi.Item{
				{ItemId: "ok", PageBreakItem: &formsapi.PageBreakItem{}},
				tt.item,
			}})
			if err == nil {
				t.Fatal("want error")
			}
			if !strings.Contains(err.Error(), "item 1") {
				t.Errorf("err = %v, want it to name item 1", err)
			}
		})
	}
}

func TestFromAPINil(t *testing.T) {
	if _, err := FromAPI(nil); err == nil {
		t.Error("want error for nil form")
	}
}

func TestToAPIItem(t *testing.T) {
	tests := []struct {
		name string
		in   Item
		want string
	}{
		{
			name: "short answer",
			in:   Item{ItemID: "i", QuestionID: "q", Type: ShortAnswer, Title: "T", Description: "D"},
			want: `{"description":"D","itemId":"i","questionItem":{"question":{"questionId":"q","required":false,"textQuestion":{"paragraph":false}}},"title":"T"}`,
		},
		{
			name: "paragraph required",
			in:   Item{Type: Paragraph, Title: "T", Required: true},
			want: `{"questionItem":{"question":{"required":true,"textQuestion":{"paragraph":true}}},"title":"T"}`,
		},
		{
			name: "radio",
			in:   Item{Type: Radio, Title: "T", Options: []string{"a", "b"}},
			want: `{"questionItem":{"question":{"choiceQuestion":{"options":[{"value":"a"},{"value":"b"}],"type":"RADIO"},"required":false}},"title":"T"}`,
		},
		{
			name: "checkbox",
			in:   Item{Type: Checkbox, Title: "T", Options: []string{"a"}},
			want: `{"questionItem":{"question":{"choiceQuestion":{"options":[{"value":"a"}],"type":"CHECKBOX"},"required":false}},"title":"T"}`,
		},
		{
			name: "dropdown",
			in:   Item{Type: Dropdown, Title: "T", Options: []string{"a"}},
			want: `{"questionItem":{"question":{"choiceQuestion":{"options":[{"value":"a"}],"type":"DROP_DOWN"},"required":false}},"title":"T"}`,
		},
		{
			name: "section",
			in:   Item{ItemID: "i", Type: Section, Title: "T"},
			want: `{"itemId":"i","pageBreakItem":{},"title":"T"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := json.Marshal(ToAPIItem(tt.in))
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if string(b) != tt.want {
				t.Errorf("JSON = %s\nwant   %s", b, tt.want)
			}
		})
	}
}

func TestToAPIItemRoundTrip(t *testing.T) {
	for _, in := range []Item{
		{ItemID: "i", QuestionID: "q", Type: ShortAnswer, Title: "T", Required: true},
		{ItemID: "i", QuestionID: "q", Type: Paragraph, Title: "T", Description: "D"},
		{ItemID: "i", QuestionID: "q", Type: Radio, Title: "T", Options: []string{"a", "b"}},
		{ItemID: "i", QuestionID: "q", Type: Checkbox, Title: "T", Options: []string{"a"}},
		{ItemID: "i", QuestionID: "q", Type: Dropdown, Title: "T", Options: []string{"a"}},
		{ItemID: "i", Type: Section, Title: "T"},
	} {
		t.Run(string(in.Type), func(t *testing.T) {
			got, err := itemFromAPI(ToAPIItem(in))
			if err != nil {
				t.Fatalf("itemFromAPI: %v", err)
			}
			if d := cmp.Diff(in, got); d != "" {
				t.Errorf("round trip (-want +got):\n%s", d)
			}
		})
	}
}
