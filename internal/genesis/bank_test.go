package genesis

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestBankSupplyDecodesOrReturnsEmpty(t *testing.T) {
	got, err := bankSupply(jsonObject{})
	if err != nil || len(got) != 0 {
		t.Fatalf("missing supply = %+v, %v; want empty", got, err)
	}
	got, err = bankSupply(jsonObject{"supply": json.RawMessage(`[{"denom":"stake","amount":"10"}]`)})
	if err != nil || !slices.Equal(got, []coinJSON{{Denom: "stake", Amount: "10"}}) {
		t.Fatalf("valid supply = %+v, %v", got, err)
	}
	if _, err := bankSupply(jsonObject{"supply": json.RawMessage(`"bad"`)}); err == nil || !strings.Contains(err.Error(), "bank supply:") {
		t.Fatalf("invalid supply err = %v, want bank supply error", err)
	}
}

func TestSortCoinsByDenom(t *testing.T) {
	coins := []coinJSON{{Denom: "uatom", Amount: "2"}, {Denom: "axrp", Amount: "1"}, {Denom: "stake", Amount: "3"}}
	sortCoinsByDenom(coins)
	want := []coinJSON{{Denom: "axrp", Amount: "1"}, {Denom: "stake", Amount: "3"}, {Denom: "uatom", Amount: "2"}}
	if !slices.Equal(coins, want) {
		t.Fatalf("sorted = %+v, want %+v", coins, want)
	}
}
