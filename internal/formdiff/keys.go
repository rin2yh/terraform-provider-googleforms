package formdiff

import (
	"errors"
	"fmt"

	"github.com/rin2yh/terraform-provider-googleforms/internal/model"
)

// AssignKeys returns a copy of remote whose keys come from prior: an item
// whose ItemID appears in prior gets that prior key, otherwise its ItemID.
func AssignKeys(remote, prior []model.Item) []model.Item {
	keyByID := make(map[string]string, len(prior))
	for _, p := range prior {
		if p.ItemID != "" {
			keyByID[p.ItemID] = p.Key
		}
	}
	out := make([]model.Item, len(remote))
	for i, r := range remote {
		r.Key = r.ItemID
		if k, ok := keyByID[r.ItemID]; ok && k != "" {
			r.Key = k
		}
		out[i] = r
	}
	return out
}

// CarryIDs returns a copy of desired whose ItemID and QuestionID come from the
// prior item with the same key and type. Items without such a prior item get
// empty IDs, since the API will assign new ones.
func CarryIDs(desired, prior []model.Item) []model.Item {
	byKey := make(map[string]model.Item, len(prior))
	for _, p := range prior {
		byKey[p.Key] = p
	}
	out := make([]model.Item, len(desired))
	for i, d := range desired {
		d.ItemID, d.QuestionID = "", ""
		if p, ok := byKey[d.Key]; ok && p.Type == d.Type {
			d.ItemID, d.QuestionID = p.ItemID, p.QuestionID
		}
		out[i] = d
	}
	return out
}

// Validate checks that items are well formed and reports every problem found.
func Validate(items []model.Item) error {
	var errs []error
	seen := make(map[string]bool, len(items))
	for i, it := range items {
		where := fmt.Sprintf("item %d (key %q)", i, it.Key)
		if it.Key == "" {
			errs = append(errs, fmt.Errorf("item %d: key is required", i))
		} else if seen[it.Key] {
			errs = append(errs, fmt.Errorf("%s: duplicate key", where))
		}
		seen[it.Key] = true
		if it.Title == "" && it.Type != model.Section {
			errs = append(errs, fmt.Errorf("%s: title is required", where))
		}

		switch it.Type {
		case model.Radio, model.Checkbox, model.Dropdown:
			if len(it.Options) == 0 {
				errs = append(errs, fmt.Errorf("%s: %s requires at least one option", where, it.Type))
			}
			opts := make(map[string]bool, len(it.Options))
			for _, o := range it.Options {
				if o == "" {
					errs = append(errs, fmt.Errorf("%s: option must not be empty", where))
				} else if opts[o] {
					errs = append(errs, fmt.Errorf("%s: duplicate option %q", where, o))
				}
				opts[o] = true
			}
		case model.ShortAnswer, model.Paragraph, model.Section:
			if len(it.Options) > 0 {
				errs = append(errs, fmt.Errorf("%s: %s does not take options", where, it.Type))
			}
			if it.Type == model.Section && it.Required {
				errs = append(errs, fmt.Errorf("%s: section cannot be required", where))
			}
		default:
			errs = append(errs, fmt.Errorf("%s: unknown type %q", where, it.Type))
		}
	}
	return errors.Join(errs...)
}
