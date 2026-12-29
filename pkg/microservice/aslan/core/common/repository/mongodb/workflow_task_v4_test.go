package mongodb

import (
	"context"
	"testing"

	"go.mongodb.org/mongo-driver/mongo"
)

func TestIsIndexNotFound(t *testing.T) {
	if !isIndexNotFound(mongo.CommandError{Code: 27}) {
		t.Fatal("missing index should be ignored")
	}
	if isIndexNotFound(mongo.CommandError{Code: 13}) || isIndexNotFound(context.DeadlineExceeded) {
		t.Fatal("permission errors and timeouts must be logged")
	}
}
