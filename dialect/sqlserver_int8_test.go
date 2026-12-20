package dialect_test

import (
	"database/sql/driver"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlserver"
)

type sqlServerDelta int8

// valueReceiverInt8 converts itself with a value-receiver Value, so rewriting
// its dynamic kind to int64 would silently drop the custom conversion.
type valueReceiverInt8 int8

func (v valueReceiverInt8) Value() (driver.Value, error) { return int64(v) * 10, nil }

// pointerReceiverInt8 converts itself only on the pointer method set.
type pointerReceiverInt8 int8

func (v *pointerReceiverInt8) Value() (driver.Value, error) {
	if v == nil {
		return nil, nil
	}

	return int64(*v) * 100, nil
}

func TestSQLServerBindsInt8AsInt64(t *testing.T) {
	t.Parallel()

	t.Run("Should convert plain and named int8 values to int64", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			in   any
			want int64
		}{
			{"negative wraps otherwise", int8(-5), -5},
			{"minimum", int8(-128), -128},
			{"maximum", int8(127), 127},
			{"named kind int8", sqlServerDelta(-5), -5},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				got := dialect.Arg(sqlserver.Dialect, tc.in)

				n, ok := got.(int64)
				if !ok {
					t.Fatalf("Arg(%T) = %#v (%T), want int64(%d)", tc.in, got, got, tc.want)
				}

				if n != tc.want {
					t.Fatalf("Arg(%v) = %d, want %d", tc.in, n, tc.want)
				}
			})
		}
	})

	t.Run("Should convert a non-nil pointer to int8 and keep nil", func(t *testing.T) {
		t.Parallel()

		v := int8(-5)
		got := dialect.Arg(sqlserver.Dialect, &v)

		p, ok := got.(*int64)
		if !ok || p == nil || *p != -5 {
			t.Fatalf("Arg(*int8) = %#v, want *int64(-5)", got)
		}

		var nilPtr *int8
		if got := dialect.Arg(sqlserver.Dialect, nilPtr); got != nilPtr {
			t.Fatalf("Arg(nil *int8) = %#v, want nil pointer preserved", got)
		}
	})

	t.Run("Should keep int8 on dialects whose driver encodes it signed", func(t *testing.T) {
		t.Parallel()

		got := dialect.Arg(postgres.Dialect, int8(-5))
		if _, ok := got.(int8); !ok {
			t.Fatalf("postgres Arg(int8) = %#v (%T), want int8 unchanged", got, got)
		}
	})

	t.Run("Should convert raw bind arguments too", func(t *testing.T) {
		t.Parallel()

		_, args, err := dialect.Bind(sqlserver.Dialect, "SELECT @p1", []any{int8(-5)})
		if err != nil {
			t.Fatalf("Bind() error = %v", err)
		}

		if len(args) != 1 {
			t.Fatalf("Bind() args = %d, want 1", len(args))
		}

		n, ok := args[0].(int64)
		if !ok || n != -5 {
			t.Fatalf("Bind() arg = %#v (%T), want int64(-5)", args[0], args[0])
		}
	})
}

func TestSQLServerInt8ValuersAreLeftAlone(t *testing.T) {
	t.Parallel()

	t.Run("value receiver keeps its Value through Arg", func(t *testing.T) {
		t.Parallel()

		got := dialect.Arg(sqlserver.Dialect, valueReceiverInt8(-5))

		v, ok := got.(valueReceiverInt8)
		require.True(t, ok, "Arg(value-receiver Valuer) = %#v (%T), want the named type", got, got)

		dv, err := v.Value()
		require.NoError(t, err)
		require.Equal(t, int64(-50), dv, "the custom Value must still run")
	})

	t.Run("pointer receiver keeps its Value through Arg", func(t *testing.T) {
		t.Parallel()

		got := dialect.Arg(sqlserver.Dialect, pointerReceiverInt8(-5))

		v, ok := got.(*pointerReceiverInt8)
		require.True(t, ok, "Arg(pointer-receiver Valuer) = %#v (%T), want *named type", got, got)

		dv, err := v.Value()
		require.NoError(t, err)
		require.Equal(t, int64(-500), dv, "the pointer Value must still run")
	})

	t.Run("value receiver keeps its Value through Bind", func(t *testing.T) {
		t.Parallel()

		_, args, err := dialect.Bind(sqlserver.Dialect, "SELECT @p1", []any{valueReceiverInt8(-5)})
		require.NoError(t, err)
		require.Len(t, args, 1)

		v, ok := args[0].(valueReceiverInt8)
		require.True(t, ok, "Bind() arg = %#v (%T), want the named type", args[0], args[0])

		dv, err := v.Value()
		require.NoError(t, err)
		require.Equal(t, int64(-50), dv)
	})

	t.Run("pointer receiver keeps its Value through Bind", func(t *testing.T) {
		t.Parallel()

		_, args, err := dialect.Bind(
			sqlserver.Dialect, "SELECT @p1", []any{pointerReceiverInt8(-5)},
		)
		require.NoError(t, err)
		require.Len(t, args, 1)

		v, ok := args[0].(*pointerReceiverInt8)
		require.True(t, ok, "Bind() arg = %#v (%T), want *named type", args[0], args[0])

		dv, err := v.Value()
		require.NoError(t, err)
		require.Equal(t, int64(-500), dv)
	})

	t.Run("a plain named int8 without Value is still coerced", func(t *testing.T) {
		t.Parallel()

		got := dialect.Arg(sqlserver.Dialect, sqlServerDelta(-5))
		n, ok := got.(int64)
		require.True(t, ok, "Arg(non-Valuer named int8) = %#v (%T), want int64", got, got)
		require.Equal(t, int64(-5), n)
	})
}
