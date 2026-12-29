package jsonstrict

import "io"

// maxOutlineMembers bounds how many members an outline keeps. A model request
// has a few dozen; a body with more is one the outline does not describe.
const maxOutlineMembers = 256

// Member is a member of the top-level object of a checked body.
type Member struct {
	// Name is the member's name with its escapes decoded.
	Name string
	// Start and End delimit its value in the body. Whitespace after the value
	// may be included.
	Start, End int64
}

// Outline says where the members of the top-level object of a body are, so
// that a reader that wants a small one ("model", "stream") need not read the
// conversation beside it.
type Outline struct {
	// Object says the body is an object.
	Object bool
	// Members are its members in the order they appear, unless Truncated.
	Members []Member
	// Truncated says the object has more members than an outline keeps, and
	// Members holds only the first of them.
	Truncated bool
}

// CheckOutline is Check, returning the outline of the body it passed.
func CheckOutline(data []byte) (*Outline, error) {
	c := newChecker()
	c.outline = &Outline{}
	if err := c.checkBytes(data); err != nil {
		return nil, err
	}
	return c.outline, nil
}

// CheckReaderOutline is CheckReader, returning the outline of the body it passed.
func CheckReaderOutline(r io.Reader) (*Outline, error) {
	c := newChecker()
	c.outline = &Outline{}
	if err := c.checkReader(r); err != nil {
		return nil, err
	}
	return c.outline, nil
}

func (o *Outline) begin(name string, at int64) {
	if len(o.Members) == maxOutlineMembers {
		o.Truncated = true
		return
	}
	o.Members = append(o.Members, Member{Name: name, Start: at, End: at})
}

func (o *Outline) end(at int64) {
	if !o.Truncated {
		o.Members[len(o.Members)-1].End = at
	}
}
