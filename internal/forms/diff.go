package forms

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	formsapi "google.golang.org/api/forms/v1"
)

// Update masks for updateItem.
const (
	maskTitle       = "title"
	maskDescription = "description"
	maskRequired    = "questionItem.question.required"
	maskOptions     = "questionItem.question.choiceQuestion.options"
)

// Diff returns the batchUpdate requests that turn current into desired. Items
// are matched by key, so both forms' items must carry keys (see AssignKeys).
// The requests are meant to be sent in order in a single batchUpdate.
// Publish state is not compared.
func Diff(current, desired Form) ([]*formsapi.Request, error) {
	if err := Validate(desired.Items); err != nil {
		return nil, fmt.Errorf("desired items: %w", err)
	}
	curByKey := make(map[string]Item, len(current.Items))
	for i, it := range current.Items {
		if it.Key == "" {
			return nil, fmt.Errorf("current item %d has no key", i)
		}
		if _, dup := curByKey[it.Key]; dup {
			return nil, fmt.Errorf("current items have duplicate key %q", it.Key)
		}
		curByKey[it.Key] = it
	}

	var reqs []*formsapi.Request
	if r := formInfoRequest(current, desired); r != nil {
		reqs = append(reqs, r)
	}
	if r := settingsRequest(current, desired); r != nil {
		reqs = append(reqs, r)
	}

	// kept reports whether a desired item reuses the current item of its key.
	kept := make(map[string]bool, len(desired.Items))
	for _, d := range desired.Items {
		if c, ok := curByKey[d.Key]; ok && c.Type == d.Type {
			kept[d.Key] = true
		}
	}

	// Delete from the end so earlier indexes stay valid.
	var work []string
	for i, c := range slices.Backward(current.Items) {
		if !kept[c.Key] {
			reqs = append(reqs, &formsapi.Request{DeleteItem: &formsapi.DeleteItemRequest{Location: location(i)}})
		}
	}
	for _, c := range current.Items {
		if kept[c.Key] {
			work = append(work, c.Key)
		}
	}

	// Fix positions front to back: after step i, work[:i+1] matches desired.
	for i, d := range desired.Items {
		if !kept[d.Key] {
			// The API assigns IDs to new items; stale ones must not be sent.
			d.ItemID, d.QuestionID = "", ""
			reqs = append(reqs, &formsapi.Request{CreateItem: &formsapi.CreateItemRequest{
				Item:     ToAPIItem(d),
				Location: location(i),
			}})
			work = slices.Insert(work, i, d.Key)
			continue
		}
		j := slices.Index(work, d.Key)
		if j == -1 {
			return nil, fmt.Errorf("internal error: key %q lost while ordering items", d.Key)
		}
		if j != i {
			reqs = append(reqs, &formsapi.Request{MoveItem: &formsapi.MoveItemRequest{
				OriginalLocation: location(j),
				NewLocation:      location(i),
			}})
			work = slices.Delete(work, j, j+1)
			work = slices.Insert(work, i, d.Key)
		}
	}
	if !slices.Equal(work, keysOf(desired.Items)) {
		return nil, errors.New("internal error: item order does not match desired")
	}

	// Updates use final positions, so they come after every create and move.
	for i, d := range desired.Items {
		if !kept[d.Key] {
			continue
		}
		c := curByKey[d.Key]
		mask := itemMask(c, d)
		if len(mask) == 0 {
			continue
		}
		it := ToAPIItem(d)
		it.ItemId = c.ItemID
		if it.QuestionItem != nil {
			it.QuestionItem.Question.QuestionId = c.QuestionID
		}
		// Send masked fields even when they are being cleared.
		if slices.Contains(mask, maskTitle) {
			it.ForceSendFields = append(it.ForceSendFields, "Title")
		}
		if slices.Contains(mask, maskDescription) {
			it.ForceSendFields = append(it.ForceSendFields, "Description")
		}
		reqs = append(reqs, &formsapi.Request{UpdateItem: &formsapi.UpdateItemRequest{
			Item:       it,
			Location:   location(i),
			UpdateMask: strings.Join(mask, ","),
		}})
	}
	return reqs, nil
}

func formInfoRequest(current, desired Form) *formsapi.Request {
	info := &formsapi.Info{}
	var mask []string
	if current.Title != desired.Title {
		info.Title = desired.Title
		info.ForceSendFields = append(info.ForceSendFields, "Title")
		mask = append(mask, "title")
	}
	if current.Description != desired.Description {
		info.Description = desired.Description
		info.ForceSendFields = append(info.ForceSendFields, "Description")
		mask = append(mask, "description")
	}
	if len(mask) == 0 {
		return nil
	}
	return &formsapi.Request{UpdateFormInfo: &formsapi.UpdateFormInfoRequest{
		Info:       info,
		UpdateMask: strings.Join(mask, ","),
	}}
}

func settingsRequest(current, desired Form) *formsapi.Request {
	// An empty desired value means "not managed"; sending it would ask the
	// API for EMAIL_COLLECTION_TYPE_UNSPECIFIED.
	if desired.EmailCollectionType == "" || current.EmailCollectionType == desired.EmailCollectionType {
		return nil
	}
	return &formsapi.Request{UpdateSettings: &formsapi.UpdateSettingsRequest{
		Settings:   &formsapi.FormSettings{EmailCollectionType: desired.EmailCollectionType},
		UpdateMask: "emailCollectionType",
	}}
}

// itemMask lists the updateItem mask paths whose values differ.
func itemMask(current, desired Item) []string {
	var mask []string
	if current.Title != desired.Title {
		mask = append(mask, maskTitle)
	}
	if current.Description != desired.Description {
		mask = append(mask, maskDescription)
	}
	if desired.Type == Section {
		return mask
	}
	if current.Required != desired.Required {
		mask = append(mask, maskRequired)
	}
	if _, choice := choiceTypes[desired.Type]; choice && !slices.Equal(current.Options, desired.Options) {
		mask = append(mask, maskOptions)
	}
	return mask
}

// location returns a Location that is sent even for index 0.
func location(i int) *formsapi.Location {
	return &formsapi.Location{Index: int64(i), ForceSendFields: []string{"Index"}}
}

func keysOf(items []Item) []string {
	keys := make([]string, len(items))
	for i, it := range items {
		keys[i] = it.Key
	}
	return keys
}
