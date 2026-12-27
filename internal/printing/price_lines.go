package printing

import (
	apiv1 "sourcebound/api/v1"
)

func (q PrintQuote) PriceLines(volumes []int, copies int) []*apiv1.PriceLine {
	lines := make([]*apiv1.PriceLine, len(volumes))
	for i, n := range volumes {
		unit := q.UnitAmounts[i]
		lines[i] = &apiv1.PriceLine{Volume: int32(n), Copies: int32(copies), UnitCents: unit, TotalCents: unit * int64(copies)}
		if i < len(q.LinePages) {
			pages := int32(q.LinePages[i])
			lines[i].Pages = &pages
		}
	}
	return lines
}
