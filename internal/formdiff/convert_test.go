package formdiff

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/api/forms/v1"

	"github.com/rin2yh/terraform-provider-googleforms/internal/model"
)

func textQ(id string, required, paragraph bool) *forms.QuestionItem {
	return &forms.QuestionItem{Question: &forms.Question{
		QuestionId:   id,
		Required:     required,
		TextQuestion: &forms.TextQuestion{Paragraph: paragraph},
	}}
}

func choiceQ(id, typ string, opts ...string) *forms.QuestionItem {
	cq := &forms.ChoiceQuestion{Type: typ}
	for _, o := range opts {
		cq.Options = append(cq.Options, &forms.Option{Value: o})
	}
	return &forms.QuestionItem{Question: &forms.Question{QuestionId: id, ChoiceQuestion: cq}}
}

func TestFromAPI(t *testing.T) {
	in := &forms.Form{
		FormId:       "f1",
		RevisionId:   "r1",
		ResponderUri: "https://example.com/f1",
		Info:         &forms.Info{Title: "T", Description: "D", DocumentTitle: "Doc"},
		Settings:     &forms.FormSettings{EmailCollectionType: "VERIFIED"},
		PublishSettings: &forms.PublishSettings{PublishState: &forms.PublishState{
			IsPublished: true, IsAcceptingResponses: false,
		}},
		Items: []*forms.Item{
			{ItemId: "i1", Title: "short", Description: "d1", QuestionItem: textQ("q1", true, false)},
			{ItemId: "i2", Title: "para", QuestionItem: textQ("q2", false, true)},
			{ItemId: "i3", Title: "radio", QuestionItem: choiceQ("q3", "RADIO", "a", "b")},
			{ItemId: "i4", Title: "check", QuestionItem: choiceQ("q4", "CHECKBOX", "a")},
			{ItemId: "i5", Title: "drop", QuestionItem: choiceQ("q5", "DROP_DOWN", "a")},
			{ItemId: "i6", Title: "sec", Description: "sd", PageBreakItem: &forms.PageBreakItem{}},
		},
	}
	got, err := FromAPI(in)
	if err != nil {
		t.Fatalf("FromAPI: %v", err)
	}
	want := model.Form{
		ID:                  "f1",
		Title:               "T",
		Description:         "D",
		DocumentTitle:       "Doc",
		EmailCollectionType: "VERIFIED",
		RevisionID:          "r1",
		ResponderURI:        "https://example.com/f1",
		Published:           true,
		Items: []model.Item{
			{ItemID: "i1", QuestionID: "q1", Type: model.ShortAnswer, Title: "short", Description: "d1", Required: true},
			{ItemID: "i2", QuestionID: "q2", Type: model.Paragraph, Title: "para"},
			{ItemID: "i3", QuestionID: "q3", Type: model.Radio, Title: "radio", Options: []string{"a", "b"}},
			{ItemID: "i4", QuestionID: "q4", Type: model.Checkbox, Title: "check", Options: []string{"a"}},
			{ItemID: "i5", QuestionID: "q5", Type: model.Dropdown, Title: "drop", Options: []string{"a"}},
			{ItemID: "i6", Type: model.Section, Title: "sec", Description: "sd"},
		},
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("FromAPI (-want +got):\n%s", d)
	}
}

func TestFromAPIPublish(t *testing.T) {
	tests := []struct {
		name                            string
		ps                              *forms.PublishSettings
		published, accepting, legacyPub bool
	}{
		{"legacy", nil, true, false, true},
		{"published and accepting", &forms.PublishSettings{PublishState: &forms.PublishState{IsPublished: true, IsAcceptingResponses: true}}, true, true, false},
		{"unpublished", &forms.PublishSettings{PublishState: &forms.PublishState{}}, false, false, false},
		{"no publish state", &forms.PublishSettings{}, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromAPI(&forms.Form{PublishSettings: tt.ps})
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
	q := func(mod func(*forms.Question)) *forms.QuestionItem {
		qi := textQ("q", false, false)
		mod(qi.Question)
		return qi
	}
	tests := []struct {
		name string
		item *forms.Item
	}{
		{"nil item", nil},
		{"image item", &forms.Item{ImageItem: &forms.ImageItem{}}},
		{"video item", &forms.Item{VideoItem: &forms.VideoItem{}}},
		{"text item", &forms.Item{TextItem: &forms.TextItem{}}},
		{"grid", &forms.Item{QuestionGroupItem: &forms.QuestionGroupItem{}}},
		{"question without body", &forms.Item{QuestionItem: &forms.QuestionItem{}}},
		{"scale", &forms.Item{QuestionItem: &forms.QuestionItem{Question: &forms.Question{ScaleQuestion: &forms.ScaleQuestion{}}}}},
		{"date", &forms.Item{QuestionItem: &forms.QuestionItem{Question: &forms.Question{DateQuestion: &forms.DateQuestion{}}}}},
		{"unknown choice type", &forms.Item{QuestionItem: choiceQ("q", "WHATEVER", "a")}},
		{"question image", &forms.Item{QuestionItem: &forms.QuestionItem{Image: &forms.Image{}, Question: textQ("q", false, false).Question}}},
		{"grading", &forms.Item{QuestionItem: q(func(q *forms.Question) { q.Grading = &forms.Grading{} })}},
		{"other option", &forms.Item{QuestionItem: func() *forms.QuestionItem {
			qi := choiceQ("q", "RADIO", "a")
			qi.Question.ChoiceQuestion.Options = append(qi.Question.ChoiceQuestion.Options, &forms.Option{IsOther: true})
			return qi
		}()}},
		{"go-to option", &forms.Item{QuestionItem: func() *forms.QuestionItem {
			qi := choiceQ("q", "RADIO", "a")
			qi.Question.ChoiceQuestion.Options[0].GoToAction = "SUBMIT_FORM"
			return qi
		}()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := FromAPI(&forms.Form{Items: []*forms.Item{
				{ItemId: "ok", PageBreakItem: &forms.PageBreakItem{}},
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
		in   model.Item
		want string
	}{
		{
			name: "short answer",
			in:   model.Item{ItemID: "i", QuestionID: "q", Type: model.ShortAnswer, Title: "T", Description: "D"},
			want: `{"description":"D","itemId":"i","questionItem":{"question":{"questionId":"q","required":false,"textQuestion":{"paragraph":false}}},"title":"T"}`,
		},
		{
			name: "paragraph required",
			in:   model.Item{Type: model.Paragraph, Title: "T", Required: true},
			want: `{"questionItem":{"question":{"required":true,"textQuestion":{"paragraph":true}}},"title":"T"}`,
		},
		{
			name: "radio",
			in:   model.Item{Type: model.Radio, Title: "T", Options: []string{"a", "b"}},
			want: `{"questionItem":{"question":{"choiceQuestion":{"options":[{"value":"a"},{"value":"b"}],"type":"RADIO"},"required":false}},"title":"T"}`,
		},
		{
			name: "checkbox",
			in:   model.Item{Type: model.Checkbox, Title: "T", Options: []string{"a"}},
			want: `{"questionItem":{"question":{"choiceQuestion":{"options":[{"value":"a"}],"type":"CHECKBOX"},"required":false}},"title":"T"}`,
		},
		{
			name: "dropdown",
			in:   model.Item{Type: model.Dropdown, Title: "T", Options: []string{"a"}},
			want: `{"questionItem":{"question":{"choiceQuestion":{"options":[{"value":"a"}],"type":"DROP_DOWN"},"required":false}},"title":"T"}`,
		},
		{
			name: "section",
			in:   model.Item{ItemID: "i", Type: model.Section, Title: "T"},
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
	for _, in := range []model.Item{
		{ItemID: "i", QuestionID: "q", Type: model.ShortAnswer, Title: "T", Required: true},
		{ItemID: "i", QuestionID: "q", Type: model.Paragraph, Title: "T", Description: "D"},
		{ItemID: "i", QuestionID: "q", Type: model.Radio, Title: "T", Options: []string{"a", "b"}},
		{ItemID: "i", QuestionID: "q", Type: model.Checkbox, Title: "T", Options: []string{"a"}},
		{ItemID: "i", QuestionID: "q", Type: model.Dropdown, Title: "T", Options: []string{"a"}},
		{ItemID: "i", Type: model.Section, Title: "T"},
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
