package ui

import (
	"context"
	"errors"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	ff "github.com/lczyk/gitgum/src/fuzzyfinder"
)

func TestConfirmWith(t *testing.T) {
	tests := []struct {
		name           string
		defaultYes     bool
		selectorReturn string
		want           bool
	}{
		{"default yes, picks yes", true, "yes", true},
		{"default yes, picks no", true, "no", false},
		{"default no, picks yes", false, "yes", true},
		{"default no, picks no", false, "no", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := confirmWith(
				func(_ string, _ []string, _ ...string) (string, error) {
					return tc.selectorReturn, nil
				},
				"Test?", tc.defaultYes,
			)
			require.NoError(t, err)
			assert.Equal(t, got, tc.want)
		})
	}
}

func TestConfirmWithSelectorError(t *testing.T) {
	sentinel := errors.New("boom")
	_, err := confirmWith(
		func(_ string, _ []string, _ ...string) (string, error) {
			return "", sentinel
		},
		"Test?", true,
	)
	assert.Error(t, err, sentinel)
}

func TestSelectEmptyOptions(t *testing.T) {
	_, err := Select("test", nil)
	assert.Error(t, err, assert.AnyError, "expected error for empty options")
}

func TestSelectAbortMapsToErrCancelled(t *testing.T) {
	_, err := selectWith(func(_ context.Context, _ *ff.Feed, _ ff.Opt) (ff.Result, error) {
		return ff.Result{}, ff.ErrAbort
	}, 10, "test", []string{"a"})
	assert.Error(t, err, ErrCancelled)
	assert.That(t, !errors.Is(err, ErrInterrupted), "esc is not an interrupt")
}

func TestSelectInterruptIsACancelToo(t *testing.T) {
	_, err := selectWith(func(_ context.Context, _ *ff.Feed, _ ff.Opt) (ff.Result, error) {
		return ff.Result{}, ff.ErrInterrupt
	}, 10, "test", []string{"a"})
	assert.That(t, errors.Is(err, ErrInterrupted), "got %v", err)
	assert.That(t, errors.Is(err, ErrCancelled), "got %v", err)
}

// Enter with nothing selectable returns an empty result and no error; a picker
// that offers no other way out reads that as the user backing out.
func TestSelectEmptySelectionMapsToErrCancelled(t *testing.T) {
	_, err := selectWith(func(_ context.Context, _ *ff.Feed, _ ff.Opt) (ff.Result, error) {
		return ff.Result{Query: "nope"}, nil
	}, 10, "test", []string{"a"})
	assert.Error(t, err, ErrCancelled)
}

func TestSelectFinderError(t *testing.T) {
	sentinel := errors.New("boom")
	_, err := selectWith(func(_ context.Context, _ *ff.Feed, _ ff.Opt) (ff.Result, error) {
		return ff.Result{}, sentinel
	}, 10, "test", []string{"a"})
	assert.Error(t, err, sentinel)
}
