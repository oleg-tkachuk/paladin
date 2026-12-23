//go:build sdkconformance

package conformance

import (
	"os"
	"testing"

	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// The environment the stack gate sets.
const (
	envDataURL    = "PALADIN_SDK_DATA_URL"
	envToken      = "PALADIN_SDK_TOKEN"
	envCollection = "PALADIN_SDK_COLLECTION"
	// envVersionedCollection is a collection on a bucket with versioning on.
	envVersionedCollection = "PALADIN_SDK_VERSIONED_COLLECTION"
)

func setup(t *testing.T) env {
	t.Helper()
	url, token, collection, versioned := os.Getenv(envDataURL), os.Getenv(envToken), os.Getenv(envCollection), os.Getenv(envVersionedCollection)
	if url == "" || token == "" || collection == "" || versioned == "" {
		t.Fatalf("set %s, %s, %s and %s: under the sdkconformance tag a missing server is a failure, not a skip",
			envDataURL, envToken, envCollection, envVersionedCollection)
	}
	name, err := paladin.ParseCollectionName(collection)
	if err != nil {
		t.Fatal(err)
	}
	versionedName, err := paladin.ParseCollectionName(versioned)
	if err != nil {
		t.Fatal(err)
	}
	p, err := paladin.Connect(paladin.Endpoints{Data: url}, paladin.WithTokens(paladin.StaticToken(token)))
	if err != nil {
		t.Fatal(err)
	}
	return env{data: p.Data, collection: name, versioned: versionedName}
}

func TestScenarios(t *testing.T) {
	e := setup(t)
	for name, run := range scenarios {
		t.Run(name, func(t *testing.T) { run(t, e) })
	}
}
