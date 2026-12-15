package sol

// Budget measures cost in equivalent cached input tokens. Summary output,
// re-writing the retained tail and unpaid costs of a prior compact all
// count against the estimated savings. A forecast is never a billing fact.
type Budget struct {
	Growth, Previous, Since int
	Debt, Repayment         float64
}

func (b *Budget) Observe(tokens, requests int) {
	if b.Previous > 0 && tokens > b.Previous {
		delta := (tokens - b.Previous) / max(1, requests)
		if b.Growth == 0 {
			b.Growth = delta
		} else {
			b.Growth = (b.Growth + delta) / 2
		}
	}
	b.Previous = tokens
	b.Debt = max(0, b.Debt-b.Repayment*float64(requests))
	b.Since += requests
}

const SummaryTokens = 1000

func (b Budget) Decision(window, reserve, removable, requests int, ratio float64) string {
	if window <= reserve || b.Previous <= 0 || removable <= SummaryTokens || removable > b.Previous {
		return ""
	}
	if b.Previous+max(b.Growth, SummaryTokens) >= window-reserve {
		return "pressure"
	}
	if b.Since < 2 {
		return ""
	}
	retained := b.Previous - removable + SummaryTokens
	cost := float64(b.Previous) + float64(retained)*max(0, ratio-1) + float64(SummaryTokens)*ratio + b.Debt
	if float64(removable-SummaryTokens)*float64(requests) > cost {
		return "economic"
	}
	return ""
}

func (b *Budget) Compacted(after int, ratio float64) {
	b.Debt += float64(after) * max(0, ratio-1)
	b.Repayment = float64(max(0, b.Previous-after))
	b.Previous, b.Since, b.Growth = 0, 0, 0
}
