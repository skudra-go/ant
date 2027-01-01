package meta

// OfContext returns the models of db, a pointer to a context struct, and those their
// relations reach, each configured. Package ant sets it, for its sibling packages: only
// ant can ask a Table for its model, as reflection doesn't list a method that has type
// parameters, and no other package can name an unexported one (decision 355).
var OfContext func(db any) ([]*Model, error)
