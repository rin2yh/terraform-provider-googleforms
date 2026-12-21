// Package formdiff converts between the API and model representations of a
// form and computes the batchUpdate requests needed to reconcile them.
package formdiff

import (
	"errors"
	"fmt"

	"google.golang.org/api/forms/v1"

	"github.com/rin2yh/terraform-provider-googleforms/internal/model"
)

// choiceTypes maps the choice item types to the API's ChoiceQuestion.type.
var choiceTypes = map[model.ItemType]string{
	model.Radio:    "RADIO",
	model.Checkbox: "CHECKBOX",
	model.Dropdown: "DROP_DOWN",
}

// FromAPI converts an API form into the model representation. Item keys are
// left empty; AssignKeys fills them. Items the model cannot represent are an
// error rather than being dropped, because dropping them would delete them
// (and their responses) on the next apply.
func FromAPI(f *forms.Form) (model.Form, error) {
	if f == nil {
		return model.Form{}, errors.New("form is nil")
	}
	out := model.Form{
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
			return model.Form{}, fmt.Errorf("item %d (id %q): %w", i, id, err)
		}
		out.Items = append(out.Items, mi)
	}
	return out, nil
}

func itemFromAPI(it *forms.Item) (model.Item, error) {
	if it == nil {
		return model.Item{}, errors.New("item is nil")
	}
	out := model.Item{
		ItemID:      it.ItemId,
		Title:       it.Title,
		Description: it.Description,
	}
	switch {
	case it.PageBreakItem != nil:
		out.Type = model.Section
		return out, nil
	case it.QuestionItem != nil && it.QuestionItem.Question != nil:
	default:
		return model.Item{}, errors.New("unsupported item kind (only text, choice and page break items are supported)")
	}
	if it.QuestionItem.Image != nil {
		return model.Item{}, errors.New("question images are not supported")
	}
	q := it.QuestionItem.Question
	if q.Grading != nil {
		return model.Item{}, errors.New("quiz grading is not supported")
	}
	out.QuestionID = q.QuestionId
	out.Required = q.Required
	switch {
	case q.TextQuestion != nil:
		out.Type = model.ShortAnswer
		if q.TextQuestion.Paragraph {
			out.Type = model.Paragraph
		}
	case q.ChoiceQuestion != nil:
		t, err := choiceTypeFromAPI(q.ChoiceQuestion.Type)
		if err != nil {
			return model.Item{}, err
		}
		out.Type = t
		for _, o := range q.ChoiceQuestion.Options {
			if o == nil {
				return model.Item{}, errors.New("choice option is nil")
			}
			if o.IsOther || o.GoToAction != "" || o.GoToSectionId != "" || o.Image != nil {
				return model.Item{}, fmt.Errorf("choice option %q uses unsupported features (other, go-to or image)", o.Value)
			}
			out.Options = append(out.Options, o.Value)
		}
	default:
		return model.Item{}, errors.New("unsupported question kind (only text and choice questions are supported)")
	}
	return out, nil
}

func choiceTypeFromAPI(s string) (model.ItemType, error) {
	for t, v := range choiceTypes {
		if v == s {
			return t, nil
		}
	}
	return "", fmt.Errorf("unsupported choice question type %q", s)
}

// ToAPIItem converts a model item into an API item. Zero-valued booleans that
// carry meaning are listed in ForceSendFields so they survive omitempty.
func ToAPIItem(it model.Item) *forms.Item {
	out := &forms.Item{
		ItemId:      it.ItemID,
		Title:       it.Title,
		Description: it.Description,
	}
	if it.Type == model.Section {
		out.PageBreakItem = &forms.PageBreakItem{}
		return out
	}
	q := &forms.Question{
		QuestionId:      it.QuestionID,
		Required:        it.Required,
		ForceSendFields: []string{"Required"},
	}
	switch it.Type {
	case model.ShortAnswer, model.Paragraph:
		q.TextQuestion = &forms.TextQuestion{
			Paragraph:       it.Type == model.Paragraph,
			ForceSendFields: []string{"Paragraph"},
		}
	case model.Radio, model.Checkbox, model.Dropdown:
		cq := &forms.ChoiceQuestion{Type: choiceTypes[it.Type]}
		for _, v := range it.Options {
			cq.Options = append(cq.Options, &forms.Option{Value: v})
		}
		q.ChoiceQuestion = cq
	}
	out.QuestionItem = &forms.QuestionItem{Question: q}
	return out
}
