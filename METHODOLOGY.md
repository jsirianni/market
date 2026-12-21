# How market ranks candidates

Each evaluation uses one snapshot and one policy. A screen ranks eligible matches. A company report shows the same tests, including failed tests and advisory measures.

## Eligibility and decisions

The [provider rules](PROVIDERS.md) restrict the standard screens to identifiable US operating companies with USD financials. The CLI excludes financial companies, REITs, foreign reporters, depositary receipts, funds, OTC listings, unverified share classes and other unsupported securities. Sector-specific leverage and cash flow measures would require separate models.

**Earnings** requires positive common equity and common earnings, P/E at most 15, free cash flow yield at least 6% and debt/equity at most 1.

**Assets** requires positive common equity, debt/equity at most 1 and current ratio at least 1.5. The company must also trade at or below 80% of tangible book or two thirds of net current assets. A loss is flagged and affects ranking.

For required conditions any known failure rejects the stock. Otherwise a missing required value makes the decision insufficient. For the alternative asset tests, one passing branch suffices. An unavailable alternative prevents a definitive rejection when all the others fail. Disabled filters do not vote.

## Ranking

One quality point each is available for debt/equity at most 0.5, current ratio at least 2, ROIC at least 10%, and interest coverage at least 4. Verified zero interest and zero debt earn the interest safety point. Unknown values never earn points. The denominator stays four.

- Earnings sorts by descending quality, ascending P/E and descending cash flow yield.
- Assets sorts by profitability first, then descending quality, lowest qualifying multiple divided by its enabled threshold, then lowest leverage. Profitable issuers come before nonpositive earnings and then unknown earnings.
- Missing secondary values sort last. Ticker and CIK resolve remaining ties. Comparisons use full precision even when displayed amounts round to the same number.

## Ratios and source periods

Read [the fact selection rules](DATA.md) for tag names, units, amendments, input periods and availability. Flows below cover the trailing year unless stated otherwise. Balance sheet inputs use the latest eligible reporting end. M is the unadjusted close times aligned common shares. B is common book equity and E is common earnings.

| Metric | Formula and validity | Reference threshold |
| --- | --- | --- |
| P/E | M / E, positive E | ≤ 15 |
| P/B | M / B, positive B | ≤ 1 |
| Price/tangible book | M / (B − goodwill − other intangibles), positive denominator | ≤ 0.8 |
| EV/EBITDA | (M + debt + preferred claims + minority interest − cash) / (EBIT + DD&A). Flag negative EV and withhold the multiple. Require positive EBITDA. | ≤ 8 |
| Free cash flow yield | (Operating cash flow − purchases of property, plant and equipment) / M | ≥ 6% |
| Debt/equity | Interest-bearing debt / B, positive B | ≤ 1 |
| Current ratio | Current assets / current liabilities, positive denominator | ≥ 1.5 for assets |
| ROIC | After-tax operating income / average invested capital | ≥ 10% |
| Interest coverage | EBIT / gross interest expense, positive expense | ≥ 4 |
| Piotroski F-score | Nine annual financial signals, all required for a total | ≥ 7 |
| Graham discount | 1 − M / √(22.5 × E × B). Require E and B separately positive. | ≥ 25% |
| Price/NCAV | M / (current assets − liabilities − preferred claims − minority interest), positive reconciled denominator | ≤ 2/3 |

These research thresholds are assumptions. Only enabled strategy filters decide eligibility. The reference values for other measures provide context and do not add extra mandatory conditions. A company can pass the earnings screen and fail the asset screen.

EBIT equals consolidated profit plus income tax and interest. The DD&A proxy may include depletion.

Invested capital is common equity plus preferred claims, minority interest and debt, less cash. ROIC uses the average of opening and closing invested capital for the trailing year. Both balances must be positive. Common equity can be zero or negative in this calculation, though both screens still require positive equity. After-tax operating income equals operating income times one minus the effective tax rate. The tax rate equals tax expense divided by pretax profit. Require positive pretax profit and a rate between zero and one inclusive.

NCAV requires total assets to equal common book value plus liabilities and all verified senior claims. If current assets or current liabilities exceed their respective totals, both NCAV and current ratio are unavailable. The annual liquidity signal uses the same consistency checks for each fiscal year. See [Graham's formula](https://corporatefinanceinstitute.com/assets/The-Complete-Guide-to-Trading.pdf#page=63) and [the NCAV study](https://www.ivey.uwo.ca/media/3775553/testing_benjamin_grahams_net_current_asset_value_strategy_in_london.pdf).

The [Piotroski signals](https://www.ivey.uwo.ca/media/3775523/value_investing_the_use_of_historical_financial_statement_information.pdf) test positive ROA, positive operating cash flow, improving ROA, cash flow above profit, declining long-term leverage, improving liquidity, no common issuance, improving gross margin and improving asset turnover. Use beginning assets for ROA and turnover and average assets for leverage. Report individual signals even if the whole score is unavailable. The score is advisory.

## Worked synthetic example

Use millions of dollars and millions of shares except for prices. All three issuers have 10 million shares, common earnings of 10, book equity of 130, debt of 26, intangibles of 5, current assets of 100 and current liabilities of 50.

| Ticker | Price | Capitalization | Operating cash flow | CapEx | P/E | FCF yield |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| SYNA | $10 | 100 | 14 | 6 | 10 | 8% |
| SYNB | $16 | 160 | 22 | 6 | 16 | 10% |
| SYNC | $10 | 100 | 14 | Unknown | 10 | Unknown |

SYNA has debt/equity of 26 / 130 = 0.2, current ratio of 100 / 50 = 2 and tangible book multiple of 100 / 125 = 0.8. Operating income of 15, tax rate of 20% and average invested capital of 120 give ROIC of 10%. EBIT of 14.5 and interest of 2 yield coverage of 7.25. It earns four points and passes both screens.

SYNB earns three points because interest expense is missing. It enters the earnings screen at `--max-pe 16`. SYNC can qualify for the asset screen while its earnings result stays insufficient. Try `market company SYNB --demo --max-pe 16` to reconcile the changed decision.
