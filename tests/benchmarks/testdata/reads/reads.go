// Package reads is a package of an application that reads whole rows of its models and
// builds no query. TestTableReadsWithoutQuery looks at what that compiles.
package reads

import (
	"context"

	"github.com/skudra-go/ant/tests/benchmarks/testdata/holds/store"
)

// Service reads a model in each way that Table has for it.
type Service struct{ DB *store.DB }

// Read calls them.
func (s Service) Read(ctx context.Context, id int64) error {
	found, err := s.DB.Counted.Find(ctx, id)
	if err != nil {
		return err
	}

	if err := s.DB.Counted.Reload(ctx, found); err != nil {
		return err
	}

	if _, err := s.DB.Counted.FindKey(ctx, id); err != nil {
		return err
	}

	if _, err := s.DB.Counted.All(ctx); err != nil {
		return err
	}

	if _, err := s.DB.Counted.First(ctx); err != nil {
		return err
	}

	if _, err := s.DB.Counted.Single(ctx); err != nil {
		return err
	}

	if _, err := s.DB.Counted.Count(ctx); err != nil {
		return err
	}

	if _, err := s.DB.Counted.Exists(ctx); err != nil {
		return err
	}

	if _, err := s.DB.Counted.Page(ctx, 1, 20); err != nil {
		return err
	}

	if _, err := s.DB.Counted.After(ctx, "", 20); err != nil {
		return err
	}

	for _, err := range s.DB.Counted.Each(ctx) {
		if err != nil {
			return err
		}
	}

	return s.DB.Counted.DeleteByID(ctx, id)
}
