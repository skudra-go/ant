package exec

import "context"

// Wrote tells a context, a pointer to a struct that embeds ant.Context, that it wrote, so
// that its next reads go to the primary, as WithStickyWrites says. Package ant sets it,
// for pgxext, whose writes run on a connection that ant does not see.
var Wrote func(ctx context.Context, db any)
