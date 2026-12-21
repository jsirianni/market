package normalize

import (
	"slices"

	"github.com/jsirianni/market/internal/domain"
)

const (
	preferredOutstanding = "PreferredStockSharesOutstanding"
	preferredIssued      = "PreferredStockSharesIssued"
	temporaryEquity      = "TemporaryEquityCarryingAmountIncludingPortionAttributableToNoncontrollingInterests"
	preferredAdjustments = "PreferredStockDividendsAndOtherAdjustments"
	totalEquity          = "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest"
	capitalPurchases     = "PaymentsToAcquirePropertyPlantAndEquipment"
	interestExpense      = "InterestExpense"
	depreciationExpense  = "DepreciationDepletionAndAmortization"
)

func (idx *index) populate(s *domain.Stock) {
	c := idx.calendar()
	annual := c.annual(s.End)
	t := c.trailing(s.End, annual)
	idx.capital(s, at(s.End), "")
	if t.opening != "" {
		idx.capital(s, at(t.opening), "open_")
	} else {
		idx.notes["No comparable trailing year"] = true
	}
	for key, tag := range map[string]string{
		"assets": "Assets", "liabilities": "Liabilities", "ca": "AssetsCurrent", "cl": "LiabilitiesCurrent",
	} {
		idx.put(s, key, idx.nonnegative(idx.get(at(s.End), tag), key))
	}
	ints := idx.reconcile(at(s.End), "IntangibleAssetsNetIncludingGoodwill", "Goodwill", "IntangibleAssetsNetExcludingGoodwill")
	idx.put(s, "intangibles", ints)
	for key, tag := range map[string]string{
		"cfo": "NetCashProvidedByUsedInOperatingActivities", "capex": capitalPurchases,
		"profit": "ProfitLoss", "tax": "IncomeTaxExpenseBenefit", "operating": "OperatingIncomeLoss",
		"interest": interestExpense, "da": depreciationExpense,
	} {
		v := idx.flow(t, tag)
		if nonnegativeFlow(tag) {
			v = idx.nonnegative(v, key)
			// A negative component can turn into a positive trailing value
			// when subtracted as prior YTD. Reject the source sign as well.
			for _, src := range v.src {
				if decimal(src.Value).Sign() < 0 {
					idx.notes["Invalid negative component in "+key] = true
					v = value{}
					break
				}
			}
		}
		idx.put(s, key, v)
	}
	if s.Inputs["da"] != "" {
		idx.notes["DD&A proxy includes any depletion"] = true
	}
	e := idx.flow(t, "NetIncomeLossAvailableToCommonStockholdersBasic")
	if e.n == nil && !idx.hasConflict("NetIncomeLossAvailableToCommonStockholdersBasic", t.opening) {
		parent := idx.flow(t, "NetIncomeLoss")
		adjustment := idx.flow(t, preferredAdjustments)
		if adjustment.n != nil {
			e = parent.minus(adjustment)
		} else if s.Inputs["preferred"] == "0" && s.Inputs["open_preferred"] == "0" &&
			!idx.interimClaims(t.opening) {
			e = parent
			e.src = slices.Concat(e.src, s.Sources["preferred"], s.Sources["open_preferred"])
		}
	}
	idx.put(s, "earnings", e)
	if annual.end != "" && days(annual.end, s.End) <= 280 {
		// The latest year's ROA needs its opening balance even without prior flows.
		opening := before(annual.start)
		idx.put(s, "assets_0", idx.assetsAt(annual.end))
		idx.put(s, "assets_1", idx.assetsAt(opening))
		idx.history(s, annual, "_0")
		if prior := c.annual(opening); prior.end == opening {
			idx.history(s, prior, "_1")
			idx.put(s, "assets_2", idx.assetsAt(before(prior.start)))
		}
	}
}

func nonnegativeFlow(tag string) bool {
	return tag == capitalPurchases || tag == interestExpense || tag == depreciationExpense
}

// A missing observation cannot establish zero. Use this check only to detect
// evidence against a separately established zero balance.
func contradictsZero(entries map[string]entry, tags ...string) bool {
	for _, tag := range tags {
		if e, ok := entries[tag]; ok && (e.conflict || decimal(e.fact.Value).Sign() != 0) {
			return true
		}
	}
	return false
}

// A preferred issue may have been redeemed before year end. An incomplete
// series of adjustments cannot tell us the total available to common holders.
func (idx *index) interimClaims(since string) bool {
	for p, entries := range idx.rows {
		if p.end > since && p.end <= idx.end && contradictsZero(entries,
			preferredOutstanding, preferredIssued, temporaryEquity, preferredAdjustments) {
			idx.notes["Incomplete preferred adjustments during trailing year"] = true
			return true
		}
	}
	return false
}

func (idx *index) hasConflict(tag, since string) bool {
	for p, entries := range idx.rows {
		if p.end > since && entries[tag].conflict {
			return true
		}
	}
	return false
}

func (idx *index) nonnegative(v value, label string) value {
	if v.n != nil && v.n.Sign() < 0 {
		idx.notes["Invalid negative "+label] = true
		return value{}
	}
	return v
}

// reconcile accepts a reported total or both disjoint components, never their sum.
func (idx *index) reconcile(p period, total, first, second string) value {
	direct := idx.get(p, total)
	a, b := idx.get(p, first), idx.get(p, second)
	// Each component is a lower bound even if its counterpart is absent.
	for _, v := range []value{a, b} {
		if v.n != nil && (v.n.Sign() < 0 || direct.n != nil && v.n.Cmp(direct.n) > 0) {
			idx.notes["Inconsistent component for "+total+" on "+p.end] = true
			return value{}
		}
	}
	if idx.rows[p][first].conflict || idx.rows[p][second].conflict {
		return value{}
	}
	parts := a.plus(b)
	if direct.n == nil {
		if idx.rows[p][total].conflict {
			return value{}
		}
		return parts
	}
	if parts.n != nil && direct.n.Cmp(parts.n) != 0 {
		idx.notes["Inconsistent total for "+total+" on "+p.end] = true
		return value{}
	}
	return idx.nonnegative(direct, total)
}

func (idx *index) longDebt(p period) value {
	return idx.reconcile(p, "LongTermDebt", "LongTermDebtCurrent", "LongTermDebtNoncurrent")
}

func (idx *index) capital(s *domain.Stock, p period, prefix string) {
	debt := idx.nonnegative(idx.get(p, "ShortTermBorrowings"), "short-term debt").plus(idx.longDebt(p))
	idx.put(s, prefix+"debt", debt)
	idx.put(s, prefix+"cash", idx.nonnegative(idx.get(p, "CashAndCashEquivalentsAtCarryingValue"), "cash"))

	parent := idx.get(p, "StockholdersEquity")
	minority := idx.get(p, "MinorityInterest")
	implied := idx.get(p, totalEquity).minus(parent)
	residual := idx.get(p, "Assets").minus(idx.get(p, "Liabilities")).minus(parent)
	entries := idx.rows[p]
	if minority.n == nil {
		if implied.n != nil {
			minority = implied
		} else if residual.n != nil && residual.n.Sign() == 0 {
			minority = residual
		}
	}
	// A residual may contain temporary equity. Only exact zero can establish
	// absence of a claim. A nonzero residual requires independent support.
	if entries["MinorityInterest"].conflict || entries[totalEquity].conflict ||
		entries["StockholdersEquity"].conflict || entries["Assets"].conflict || entries["Liabilities"].conflict ||
		minority.n != nil && minority.n.Sign() < 0 ||
		implied.n != nil && implied.n.Cmp(minority.n) != 0 ||
		residual.n != nil && (minority.n == nil || residual.n.Cmp(minority.n) != 0) {
		idx.notes["Unreconciled senior claims on "+p.end] = true
		return
	}
	idx.put(s, prefix+"minority", minority)
	// Par value and per-share preferences cannot establish a total claim.
	pref := idx.get(p, preferredOutstanding, preferredIssued)
	if pref.n == nil || contradictsZero(entries, preferredOutstanding, preferredIssued, temporaryEquity) {
		idx.notes["Unverified preferred or temporary equity on "+p.end] = true
		return
	}
	idx.put(s, prefix+"preferred", pref)
	parent.src = slices.Concat(parent.src, pref.src)
	idx.put(s, prefix+"book", parent)
}

func (idx *index) assetsAt(end string) value {
	return idx.nonnegative(idx.get(at(end), "Assets"), "assets")
}

func (idx *index) history(s *domain.Stock, fy period, suffix string) {
	end := at(fy.end)
	for key, tag := range map[string]string{"liabilities": "Liabilities", "ca": "AssetsCurrent", "cl": "LiabilitiesCurrent"} {
		idx.put(s, key+suffix, idx.nonnegative(idx.get(end, tag), key))
	}
	idx.put(s, "ltdebt"+suffix, idx.longDebt(end))
	idx.put(s, "profit"+suffix, idx.get(fy, "ProfitLoss"))
	idx.put(s, "cfo"+suffix, idx.get(fy, "NetCashProvidedByUsedInOperatingActivities"))
	revenue := idx.get(fy, "RevenueFromContractWithCustomerExcludingAssessedTax", "Revenues", "SalesRevenueNet")
	idx.put(s, "revenue"+suffix, revenue)
	gross := idx.get(fy, "GrossProfit")
	if gross.n == nil && !idx.rows[fy]["GrossProfit"].conflict {
		gross = revenue.minus(idx.get(fy, "CostOfRevenue"))
	}
	idx.put(s, "gross"+suffix, gross)
	issuance := idx.get(fy, "ProceedsFromIssuanceOfCommonStock")
	if issuance.n != nil && issuance.n.Sign() == 0 {
		issued := idx.get(fy, "StockIssuedDuringPeriodSharesNewIssues")
		if issued.n == nil || issued.n.Sign() != 0 {
			idx.notes["Zero issuance unconfirmed for "+fy.end] = true
			return
		}
		issuance.src = slices.Concat(issuance.src, issued.src)
	}
	idx.put(s, "issuance"+suffix, idx.nonnegative(issuance, "issuance"))
}
