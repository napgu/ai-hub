package store

import (
	"errors"
	"testing"
	"time"
)

func exampleDrawPool() DrawPool {
	card := DrawPrize{Benefit: CardBenefit{Kind: "GIFT", GugaAmount: "5"}, Stock: 20, Expiry: "forever"}
	a, b := card, card
	a.Weight = 4000
	b.Weight = 6000
	b.Benefit.GugaAmount = "10"
	return DrawPool{Name: "百川映月", Price: "10", DailyLimit: 30, Guarantee: 2, Tiers: []DrawTier{
		{Name: "涟漪", Weight: 6000, Equal: true, Prizes: []DrawPrize{card, card, card}},
		{Name: "映月", Weight: 3000, Equal: true, Prizes: []DrawPrize{card}},
		{Name: "星河", Weight: 900, Prizes: []DrawPrize{a, b}},
		{Name: "天阙", Weight: 100, Equal: true, Prizes: []DrawPrize{card}},
	}}
}

func TestDrawTierAndPrizeBoundaries(t *testing.T) {
	p := exampleDrawPool()
	for _, tc := range []struct{ tierRoll, prizeRoll, bound, tier, prize int }{
		{0, 0, 3, 0, 0}, {5999, 2, 3, 0, 2}, {6000, 0, 1, 1, 0}, {8999, 0, 1, 1, 0},
		{9000, 3999, 10000, 2, 0}, {9899, 4000, 10000, 2, 1}, {9900, 0, 1, 3, 0}, {9999, 0, 1, 3, 0},
	} {
		n := 0
		picks, err := drawWith(&p, 1, func(bound int) (int, error) {
			n++
			if n == 1 && bound == 10000 {
				return tc.tierRoll, nil
			}
			if n == 2 && bound == tc.bound {
				return tc.prizeRoll, nil
			}
			t.Fatalf("unexpected limit %d on call %d", bound, n)
			return 0, nil
		})
		if err != nil || len(picks) != 1 || picks[0] != (drawPick{Tier: tc.tier, Prize: tc.prize}) {
			t.Fatalf("%+v: got %+v %v", tc, picks, err)
		}
	}
	failure := errors.New("entropy failure")
	if got, err := drawWith(&p, 10, func(int) (int, error) { return 0, failure }); got != nil || !errors.Is(err, failure) {
		t.Fatal("randomness failure returned an award")
	}
}

func TestDrawThresholdAndHighlight(t *testing.T) {
	// Force both ends of the restricted interval as well as natural ties.
	cases := []struct {
		name               string
		threshold          int
		rolls              map[int]int
		bound, rank, first int
		forced             bool
	}{
		{"forced floor", 2, map[int]int{10: 899}, 1000, 2, 10, true},
		{"forced higher", 2, map[int]int{10: 900}, 1000, 3, 10, true},
		{"fifth and eighth above", 2, map[int]int{5: 9900, 8: 9999}, 10000, 0, 5, false},
		{"earlier equal, last higher", 2, map[int]int{1: 9000, 10: 9900}, 10000, 3, 10, false},
		{"earlier equal, last equal", 2, map[int]int{9: 9899, 10: 9000}, 10000, 2, 9, false},
		{"highest threshold", 3, map[int]int{9: 9899, 10: 99}, 100, 3, 10, true},
		{"lowest threshold all tied", 0, nil, 10000, 0, 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := exampleDrawPool()
			p.Guarantee = tc.threshold
			n := 0
			picks, err := drawWith(&p, 10, func(bound int) (int, error) {
				n++
				if n%2 == 0 {
					return bound - 1, nil
				}
				if n == 19 && bound != tc.bound {
					t.Fatalf("tenth tier bound %d, want %d", bound, tc.bound)
				}
				return tc.rolls[(n+1)/2], nil
			})
			if err != nil || len(picks) != 10 || n != 20 || picks[9].Tier != tc.rank || picks[9].Forced != tc.forced || drawHighlight(picks) != tc.first {
				t.Fatalf("unexpected picks %+v, %v", picks, err)
			}
			if tc.rank == 2 && picks[9].Prize != 1 {
				t.Fatal("forced roll lost conditional prize weights")
			}
		})
	}
}

func TestDrawPoolValidation(t *testing.T) {
	at := time.Now().UTC()
	for _, bad := range []func(*DrawPool){
		func(p *DrawPool) { p.Name = "" },
		func(p *DrawPool) { p.Price = "0" },
		func(p *DrawPool) { p.Price = "1.0000000000001" },
		func(p *DrawPool) { p.Price = "1000000001" },
		func(p *DrawPool) { p.DailyLimit = 9 },
		func(p *DrawPool) { p.Guarantee = len(p.Tiers) },
		func(p *DrawPool) { p.Tiers[0].Weight++ },
		func(p *DrawPool) { p.Tiers[0].Name = p.Tiers[1].Name },
		func(p *DrawPool) { p.Tiers[0].Prizes = nil },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].Weight = 1 },
		func(p *DrawPool) { p.Tiers[2].Prizes[0].Weight-- },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].Expiry = "" },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].Expiry = "days" },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].CardValidDays = 3 },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].Expiry = "fixed"; p.Tiers[0].Prizes[0].CardExpiresAt = &at },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].Benefit.Kind = "TOPUP" },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].BatchID = "client-batch" },
		func(p *DrawPool) { p.Tiers[0].Prizes[0].Stock = 0 },
	} {
		p := exampleDrawPool()
		if err := p.validate(at); err != nil {
			t.Fatal(err)
		}
		bad(&p)
		if err := p.validate(at); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid pool: %+v", p)
		}
	}
}
