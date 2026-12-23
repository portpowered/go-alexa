package graphql

import "strings"

// compactQuery collapses the generated document's indentation to single spaces,
// which GraphQL ignores outside string literals. Indentation is over half of the
// ListEndpointsWithStates body once JSON escapes each newline and tab, and the
// full body does not fit in the first TCP window a reused idle connection may
// send, so it can cost an extra round trip. A document with a string literal or a
// comment is returned unchanged, because whitespace is significant there.
func compactQuery(document string) string {
	if strings.ContainsAny(document, `"#`) {
		return document
	}

	return strings.Join(strings.Fields(document), " ")
}
