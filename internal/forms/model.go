package forms

// This file defines the provider-internal (model) representation of a Google
// Form.

// ItemType is the kind of a form item.
type ItemType string

// Supported item types.
const (
	ShortAnswer ItemType = "short_answer"
	Paragraph   ItemType = "paragraph"
	Radio       ItemType = "radio"
	Checkbox    ItemType = "checkbox"
	Dropdown    ItemType = "dropdown"
	Section     ItemType = "section"
)

// Item is a single item of a form.
type Item struct {
	Key         string
	ItemID      string
	QuestionID  string
	Type        ItemType
	Title       string
	Description string
	Required    bool
	Options     []string
}

// Form is the provider-internal representation of a Google Form.
type Form struct {
	ID                  string
	Title               string
	Description         string
	DocumentTitle       string
	EmailCollectionType string
	RevisionID          string
	ResponderURI        string
	Items               []Item
	Published           bool
	AcceptingResponses  bool
	LegacyPublish       bool
}
