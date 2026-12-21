package forms

import (
	"errors"
	"fmt"

	formsapi "google.golang.org/api/forms/v1"
)

// choiceTypes maps the choice item types to the API's ChoiceQuestion.type.
var choiceTypes = map[ItemType]string{
	Radio:    "RADIO",
	Checkbox: "CHECKBOX",
	Dropdown: "DROP_DOWN",
}

// FromAPI converts an API form into the model representation. Item keys are
// left empty; AssignKeys fills them. Items the model cannot represent are an
// error rather than being dropped, because dropping them would delete them
// (and their responses) on the next apply.
func FromAPI(f *formsapi.Form) (Form, error) {
	if f == nil {
		return Form{}, errors.New("form is nil")
	}
	out := Form{
		ID:           f.FormId,
		RevisionID:   f.RevisionId,
		ResponderURI: f.ResponderUri,
	}
	if f.Info != nil {
		out.Title = f.Info.Title
		out.Description = f.Info.Description
		out.DocumentTitle = f.Info.DocumentTitle
	}
	if f.Settings != nil {
		out.EmailCollectionType = f.Settings.EmailCollectionType
	}
	if f.PublishSettings == nil {
		// Forms created before publish settings existed are always published.
		out.LegacyPublish = true
		out.Published = true
	} else if ps := f.PublishSettings.PublishState; ps != nil {
		out.Published = ps.IsPublished
		out.AcceptingResponses = ps.IsAcceptingResponses
	}
	for i, it := range f.Items {
		mi, err := itemFromAPI(it)
		if err != nil {
			id := ""
			if it != nil {
				id = it.ItemId
			}
			return Form{}, fmt.Errorf("item %d (id %q): %w", i, id, err)
		}
		out.Items = append(out.Items, mi)
	}
	return out, nil
}

func itemFromAPI(it *formsapi.Item) (Item, error) {
	if it == nil {
		return Item{}, errors.New("item is nil")
	}
	out := Item{
		ItemID:      it.ItemId,
		Title:       it.Title,
		Description: it.Description,
	}
	switch {
	case it.PageBreakItem != nil:
		out.Type = Section
		return out, nil
	case it.QuestionItem != nil && it.QuestionItem.Question != nil:
	default:
		return Item{}, errors.New("unsupported item kind (only text, choice and page break items are supported)")
	}
	if it.QuestionItem.Image != nil {
		return Item{}, errors.New("question images are not supported")
	}
	q := it.QuestionItem.Question
	if q.Grading != nil {
		return Item{}, errors.New("quiz grading is not supported")
	}
	out.QuestionID = q.QuestionId
	out.Required = q.Required
	switch {
	case q.TextQuestion != nil:
		out.Type = ShortAnswer
		if q.TextQuestion.Paragraph {
			out.Type = Paragraph
		}
	case q.ChoiceQuestion != nil:
		t, err := choiceTypeFromAPI(q.ChoiceQuestion.Type)
		if err != nil {
			return Item{}, err
		}
		out.Type = t
		for _, o := range q.ChoiceQuestion.Options {
			if o == nil {
				return Item{}, errors.New("choice option is nil")
			}
			if o.IsOther || o.GoToAction != "" || o.GoToSectionId != "" || o.Image != nil {
				return Item{}, fmt.Errorf("choice option %q uses unsupported features (other, go-to or image)", o.Value)
			}
			out.Options = append(out.Options, o.Value)
		}
	default:
		return Item{}, errors.New("unsupported question kind (only text and choice questions are supported)")
	}
	return out, nil
}

func choiceTypeFromAPI(s string) (ItemType, error) {
	for t, v := range choiceTypes {
		if v == s {
			return t, nil
		}
	}
	return "", fmt.Errorf("unsupported choice question type %q", s)
}

// ToAPIItem converts a model item into an API item. Zero-valued booleans that
// carry meaning are listed in ForceSendFields so they survive omitempty.
func ToAPIItem(it Item) *formsapi.Item {
	out := &formsapi.Item{
		ItemId:      it.ItemID,
		Title:       it.Title,
		Description: it.Description,
	}
	if it.Type == Section {
		out.PageBreakItem = &formsapi.PageBreakItem{}
		return out
	}
	q := &formsapi.Question{
		QuestionId:      it.QuestionID,
		Required:        it.Required,
		ForceSendFields: []string{"Required"},
	}
	switch it.Type {
	case ShortAnswer, Paragraph:
		q.TextQuestion = &formsapi.TextQuestion{
			Paragraph:       it.Type == Paragraph,
			ForceSendFields: []string{"Paragraph"},
		}
	case Radio, Checkbox, Dropdown:
		cq := &formsapi.ChoiceQuestion{Type: choiceTypes[it.Type]}
		for _, v := range it.Options {
			cq.Options = append(cq.Options, &formsapi.Option{Value: v})
		}
		q.ChoiceQuestion = cq
	}
	out.QuestionItem = &formsapi.QuestionItem{Question: q}
	return out
}
