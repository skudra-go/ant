package ant

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// Validate checks entity against its model's rules, those of
// ModelBuilder.Validate, with no database and before any write, so that a handler
// can answer a bad request before it opens a transaction or calls another
// service. The error is the one Insert gives: a *ValidationError for each field
// that fails, joined.
//
// It checks what an Insert checks. A field with a default passes when it is zero,
// since the database fills it. Related entities are not checked, and neither is
// entity's own Validate method, which takes a ctx and is yours to call.
//
//	if err := ant.Validate(&signup); err != nil {
//		return err // ant: Signup.email: must be an email address
//	}
func Validate[E any](entity *E) error {
	model := configure[E]()
	if err := model.Err(); err != nil {
		return err
	}

	if entity == nil {
		return ErrNilEntity
	}

	return checkRules(model, unsafe.Pointer(entity), true)
}

// validateMany checks every entity of a bulk write before it sends anything, as
// Insert checks the one it writes: the rules of its fields, then its Validate
// method if they all pass. named limits the rules to the columns the write
// names, nil for all of them. insert leaves a zero default field to the
// database, as checkRules does. The error is the first bad entity's, and says
// which one it is, since a bulk write is given many (#550).
func validateMany[T any](
	ctx context.Context,
	s *state,
	model *meta.Model,
	entities []*T,
	named []*meta.Field,
	insert bool,
) error {
	if !validates(ctx) {
		return nil
	}

	// What applies is found once, so that a model with no rules costs a bulk
	// write nothing for each row.
	written := func(f *meta.Field) bool { return named == nil || slices.Contains(named, f) }

	var (
		rules  []meta.Rule
		ranged []*meta.Field
	)

	for _, rule := range model.Rules {
		if written(rule.Field) {
			rules = append(rules, rule)
		}
	}

	for _, f := range model.Writable() {
		if _, _, known := integerColumnWidth(f.Storage.Type); known && written(f) {
			ranged = append(ranged, f)
		}
	}

	hooked := hooksOf(model).validate
	if len(rules) == 0 && len(ranged) == 0 && !hooked {
		return nil
	}

	// What Validate runs with its ctx joins the transaction the write is in.
	ctx = s.joined(ctx).bound(ctx)

	for i, e := range entities {
		err := checkFields(model, unsafe.Pointer(e), insert, rules, ranged)
		if err == nil && hooked {
			n := node{model: model, entity: unsafe.Pointer(e)}
			err = n.hook(ctx, func(e any) error { return e.(Validator).Validate(ctx) })
		}

		if err != nil {
			return fmt.Errorf("entity %d of %d: %w", i+1, len(entities), err)
		}
	}

	return nil
}

// validateSet checks the values set gives to columns, which have no entity to
// check: those of Set, for an Update, a Conflict, or a Merge (#550). What the
// database works out, as for Inc, is not known here. Set has checked the width of
// an integer column already.
func validateSet(ctx context.Context, model *meta.Model, set []qb.Assignment) error {
	if len(model.Rules) == 0 || !validates(ctx) {
		return nil
	}

	var failures []error

	for _, a := range set {
		param, ok := a.Value.(qb.Param)
		if !ok {
			continue
		}

		for _, rule := range model.Rules {
			if rule.Field.Column != a.Column {
				continue
			}

			value, ok := ruleValue(rule.Field, param.Value)
			if !ok {
				continue
			}

			if err := rule.Check(value); err != nil {
				failures = append(failures, ruleError(model, rule, err))
			}
		}
	}

	return errors.Join(failures...)
}

// ruleValue returns a pointer to a copy of v as a value of f's type, for a rule to
// read, or false if it is not one.
func ruleValue(f *meta.Field, v any) (unsafe.Pointer, bool) {
	if secret, ok := v.(qb.Secret); ok {
		v = secret.V
	}

	out := reflect.New(f.Type)

	if v == nil {
		// A nil interface, the one value that has no type of its own.
		return out.UnsafePointer(), f.Type.Kind() == reflect.Interface
	}

	given := reflect.ValueOf(v)
	if !given.Type().AssignableTo(f.Type) {
		return nil, false
	}

	out.Elem().Set(given)

	return out.UnsafePointer(), true
}

// ruleError is the error of a value that rule refused.
func ruleError(model *meta.Model, rule meta.Rule, err error) error {
	return &ValidationError{Model: model.Type.Name(), Field: rule.Field.JSON, Err: err}
}
