package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/wsw/codex-gateway/internal/billing"
)

var ErrDrawUnavailable = errors.New("card draw unavailable")

// Tiers run from lowest to highest. The array position is the rank, not the
// display name, prize value or nominal probability.
type DrawPool struct {
	Version    string     `json:"version,omitempty"`
	Name       string     `json:"name"`
	Price      string     `json:"price"`
	TenPrice   string     `json:"ten_price,omitempty"`
	DailyLimit int        `json:"daily_limit"`
	Guarantee  int        `json:"guarantee"`
	Tiers      []DrawTier `json:"tiers"`
}

type DrawTier struct {
	Name   string      `json:"name"`
	Weight int         `json:"weight"`
	Equal  bool        `json:"equal"`
	Prizes []DrawPrize `json:"prizes"`
}

type DrawPrize struct {
	Benefit CardBenefit `json:"benefit"`
	Weight  int         `json:"weight"`
	Expiry  string      `json:"expiry"`
	CardTerms
	Stock      int    `json:"stock,omitempty"`
	ReceiptRef string `json:"receipt_ref,omitempty"`
	BatchID    string `json:"batch_id,omitempty"`
	Remaining  int    `json:"remaining,omitempty"`
}

type DrawPoolChange struct {
	Revision   int64     `json:"revision"`
	Pool       *DrawPool `json:"pool,omitempty"`
	QuoteToken string    `json:"quote_token,omitempty"`
}

type DrawAdmin struct {
	Revision int64     `json:"revision"`
	Live     *DrawPool `json:"live"`
	Paused   bool      `json:"paused"`
	Draft    *DrawPool `json:"draft"`
}

type DrawPreview struct {
	Pool       DrawPool `json:"pool"`
	QuoteToken string   `json:"quote_token"`
}

type DrawRequest struct {
	Version string `json:"version"`
	Count   int    `json:"count"`
	Total   string `json:"total"`
}

const drawScale = 10000

func (p *DrawPool) validate(at time.Time) error {
	if p.Version != "" || p.TenPrice != "" || p.Name == "" || strings.TrimSpace(p.Name) != p.Name || len([]rune(p.Name)) > 60 ||
		p.DailyLimit < 10 || p.DailyLimit > 10000 || len(p.Tiers) < 1 || len(p.Tiers) > 8 || p.Guarantee < 0 || p.Guarantee >= len(p.Tiers) {
		return ErrInvalid
	}
	price, err := billing.ParsePositivePrice(p.Price)
	if err != nil {
		return ErrInvalid
	}
	value, _ := billingRat(price)
	if value.Cmp(big.NewRat(1_000_000_000, 1)) > 0 {
		return ErrInvalid
	}
	var total, n int
	names, receipts := map[string]bool{}, map[string]bool{}
	for _, t := range p.Tiers {
		n += len(t.Prizes)
		if t.Name == "" || strings.TrimSpace(t.Name) != t.Name || len([]rune(t.Name)) > 16 || names[t.Name] || t.Weight < 1 || t.Weight > drawScale || len(t.Prizes) == 0 || n > 50 {
			return ErrInvalid
		}
		names[t.Name] = true
		total += t.Weight
		sum := 0
		for _, pr := range t.Prizes {
			if pr.Stock < 1 || pr.Stock > 1000 || pr.Remaining != 0 || pr.BatchID != "" ||
				pr.Weight < 0 || pr.Weight > drawScale || t.Equal != (pr.Weight == 0) || pr.CodeExpiresAt != nil || pr.CardTerms.validate("draw", at) != nil {
				return ErrInvalid
			}
			term := "forever"
			if pr.CardValidDays > 0 {
				term = "days"
			} else if pr.CardExpiresAt != nil {
				term = "fixed"
			}
			if pr.Expiry != term {
				return ErrInvalid
			}
			ref := pr.ReceiptRef
			if (pr.Benefit.Kind == "TOPUP") != (ref != "") || strings.TrimSpace(ref) != ref || len([]rune(ref)) > 128 || receipts[ref] {
				return ErrInvalid
			}
			if ref != "" {
				receipts[ref] = true
			}
			sum += pr.Weight
		}
		if !t.Equal && sum != drawScale {
			return ErrInvalid
		}
	}
	if total != drawScale {
		return ErrInvalid
	}
	return nil
}

// Never change the advertised distribution to work around low stock.
// A below-threshold card can occur at most nine times in a ten-pack.
func drawStockOK(p *DrawPool, count int) bool {
	for rank, t := range p.Tiers {
		need := count
		if count == 10 && rank < p.Guarantee {
			need = 9
		}
		for _, pr := range t.Prizes {
			if pr.Remaining < need {
				return false
			}
		}
	}
	return true
}

type drawPick struct {
	Tier, Prize int
	Forced      bool
}

func sampleDraw(p *DrawPool, count int) ([]drawPick, error) {
	return drawWith(p, count, func(n int) (int, error) {
		v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
		if err != nil {
			return 0, err
		}
		return int(v.Int64()), nil
	})
}

// A forced roll restricts only the tier interval. Its length is the sum
// of eligible weights, so their original ratio is preserved without rounding.
func drawWith(p *DrawPool, count int, choose func(int) (int, error)) ([]drawPick, error) {
	if count != 1 && count != 10 {
		return nil, ErrInvalid
	}
	picks := make([]drawPick, count)
	met := false
	for i := range picks {
		pick := &picks[i]
		pick.Forced = i == 9 && !met
		bound := drawScale
		if pick.Forced {
			pick.Tier = p.Guarantee
			for _, t := range p.Tiers[:p.Guarantee] {
				bound -= t.Weight
			}
		}
		roll, err := choose(bound)
		if err != nil {
			return nil, err
		}
		for roll >= p.Tiers[pick.Tier].Weight {
			roll -= p.Tiers[pick.Tier].Weight
			pick.Tier++
		}
		met = met || pick.Tier >= p.Guarantee
		tier := p.Tiers[pick.Tier]
		if tier.Equal {
			pick.Prize, err = choose(len(tier.Prizes))
			if err != nil {
				return nil, err
			}
		} else {
			roll, err = choose(drawScale)
			if err != nil {
				return nil, err
			}
			for roll >= tier.Prizes[pick.Prize].Weight {
				roll -= tier.Prizes[pick.Prize].Weight
				pick.Prize++
			}
		}
	}
	return picks, nil
}

// Keep the Owner's funding split out of draw receipts, previews and the
// wallet. Card use still reads and validates the full prepaid allocation.
func (c UserCard) MarshalJSON() ([]byte, error) {
	type wireCard UserCard
	if c.Source == "draw" {
		c.Benefit.CNYAmount, c.Benefit.GugaPerCNY = "", ""
	}
	return json.Marshal(wireCard(c))
}
