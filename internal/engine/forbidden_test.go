package engine

import (
	"context"
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestWhileForbiddenRetriesUntilTheBindingIsSeen(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "restore", errors.New("not yet"))
	calls := 0
	err := whileForbidden(context.Background(), func() error {
		calls++
		if calls < 3 {
			return forbidden
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("whileForbidden = %v after %d calls, want nil after 3", err, calls)
	}
}

func TestWhileForbiddenReturnsOtherErrorsAtOnce(t *testing.T) {
	other := errors.New("the API server is down")
	calls := 0
	err := whileForbidden(context.Background(), func() error {
		calls++
		return other
	})
	if !errors.Is(err, other) || calls != 1 {
		t.Fatalf("whileForbidden = %v after %d calls, want the error after 1", err, calls)
	}
}
