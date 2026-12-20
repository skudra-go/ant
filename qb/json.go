package qb

// JSONType is the type a value read from inside a JSON document is compared as.
type JSONType int

// The types a JSONValue reads a value as. Each dialect writes the cast its
// database needs, so that a comparison and an ORDER BY see a number as a number
// and a time as a time, not as text.
const (
	// JSONText is a string.
	JSONText JSONType = iota
	// JSONInteger is a whole number.
	JSONInteger
	// JSONFloat is a number with a fraction.
	JSONFloat
	// JSONBool is true or false.
	JSONBool
	// JSONTime is a time as encoding/json writes it, in RFC 3339, compared in
	// UTC.
	JSONTime
	// JSONDocument is an object or an array, as JSON text.
	JSONDocument
	// JSONScalarText is any scalar as text: a string as it is, and a number
	// or a bool as JSON writes it, as 30 or true.
	JSONScalarText
	// JSONUnsigned is a whole number from 0 up to the largest uint64, past
	// the largest bigint.
	JSONUnsigned
)

// JSONValue reads the value at Path inside the JSON document Doc, such as a
// column, as As. A missing key and a JSON null both read as NULL. An empty Path
// is the whole document.
type JSONValue struct {
	Doc  Expr
	Path []string
	As   JSONType
}

// JSONLength is the number of elements of the array at Path inside Doc, or NULL
// when the path holds anything else or nothing.
type JSONLength struct {
	Doc  Expr
	Path []string
}

// JSONHasKey matches documents whose object at Path has Key, whatever its value,
// null included.
type JSONHasKey struct {
	Doc  Expr
	Path []string
	Key  string
}

// JSONContains matches documents whose value at Path contains Value, as
// PostgreSQL's @> does: an object contains an object whose keys it has with
// values it contains, an array contains an array each of whose elements one of
// its elements contains, a scalar contains an equal scalar, and the value at Path
// itself, if it is an array, contains a scalar equal to one of its elements.
// Text is Value as JSON. Value is decoded from it: a map[string]any, an []any, a
// string, a json.Number, a bool, or nil. Sensitive binds what the condition
// compares with as a Secret, for a document that holds secrets.
type JSONContains struct {
	Doc       Expr
	Path      []string
	Text      string
	Value     any
	Sensitive bool
}

func (JSONValue) expr()  {}
func (JSONLength) expr() {}

func (JSONHasKey) cond()   {}
func (JSONContains) cond() {}
