package benchmark

import (
	"encoding/json"
	"os"
	"testing"
)

func TestProductStreamMatchesContractVectors(t *testing.T) {
	raw, err := os.ReadFile("../../contracts/fixtures/workload-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []struct {
			Seed         uint32 `json:"seed"`
			UserIndex    int    `json:"user_index"`
			ProductCount int    `json:"product_count"`
			ProductIDs   []int  `json:"product_ids"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) == 0 {
		t.Fatal("no vectors")
	}
	for _, c := range v.Cases {
		s := NewProductStream(c.Seed, c.UserIndex, c.ProductCount)
		for i, want := range c.ProductIDs {
			if got := s.Next(); got != want {
				t.Errorf("seed %d user %d request %d: got %d, want %d", c.Seed, c.UserIndex, i, got, want)
			}
		}
	}
}

func TestProductStreamStaysInRange(t *testing.T) {
	for _, count := range []int{1, 2, 100000} {
		s := NewProductStream(7, 3, count)
		for range 10000 {
			if id := s.Next(); id < 1 || id > count {
				t.Fatalf("id %d outside 1..%d", id, count)
			}
		}
	}
}
