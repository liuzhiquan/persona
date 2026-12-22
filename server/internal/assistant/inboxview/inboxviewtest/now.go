package inboxviewtest

import (
	"encoding/json"
	"os"
	"testing"
)

const inboxNowContractPath = "../../../spec/fixtures/inbox/now.json"

type NowContractCase[T any] struct {
	Name  string `json:"name"`
	Input struct {
		Item T `json:"item"`
	} `json:"input"`
	Expected struct {
		Now     string `json:"now"`
		Section string `json:"section"`
	} `json:"expected"`
}

func ReadNowContract[T any](t *testing.T) []NowContractCase[T] {
	t.Helper()
	raw, err := os.ReadFile(inboxNowContractPath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []NowContractCase[T] `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatalf("%s has no cases", inboxNowContractPath)
	}
	return fixture.Cases
}
