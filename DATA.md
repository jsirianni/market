# From a filing to a screen

The screener pairs the latest available filing data in a snapshot with its unadjusted closing price. A filing dated Saturday can change an assessment that uses Friday's close. Results identify the later filing. The SEC [does not record exact first public availability](https://www.sec.gov/about/webmaster-frequently-asked-questions), so these are research estimates, unsuitable for historical backtests.

## What a source means

The [SEC Company Facts API](https://www.sec.gov/search-filings/edgar-application-programming-interfaces) supplies standard facts for a whole reporting entity. Both an archive member and an individual lookup run through [the same normalizer](internal/normalize/company.go). Company extensions, business segments and class details can be absent.

The normalizer checks the issuer's CIK, limits each document to 32 MiB and reads at most 5,000 records for each supported concept and unit. It keeps at most four years of relevant observations plus leap days. A malformed document, a mismatched CIK or a series that exceeds a limit fails the import.

A bulk import decodes each matching Company Facts member once and derives the issuer's financials for all its listings. Each listing keeps its own price, share adjustments, sources and warnings. The importer releases the issuer's fact index before processing the next member.

The sources of an input retain its qualified tag, raw number, unit, start when applicable, end, filing date, form, accession and supplied fiscal labels. The enclosing record identifies the issuer and price date. A derived input can have multiple sources. Calculations use exact fractions before rounding for display.

## Periods and corrections

- Accept 10-K, 10-Q and their amendments. Use USD for money and shares for counts. Ignore reported periods ending after the price date and filings dated after the collection cutoff. The date of the latest eligible monetary fact determines the reporting end.
- Group by concept and actual dates. Prefer the latest eligible filing for each group. Keep unchanged facts when an amendment replaces only some items. Equal amounts on the same filing date count once. Conflicting values on that date leave the fact unavailable.
- Take balances on the selected date. Opening balances come from the day before the trailing period begins. Missing dates stay missing. Fiscal labels are descriptive because a later filing can repeat prior periods with its own fiscal year label.
- Accept duration windows of 84–98, 175–189, 266–280 and 364–371 days inclusive. These account for calendar quarters, leap years and 52 or 53 weeks. A short transition period cannot serve as a year.
- A full fiscal year requires at least one unconflicted flow reported on a 10-K or 10-K/A for that interval. Each annual flow used in a calculation must also meet this rule. For equal amounts filed on the same day, prefer the annual form. A later filing replaces the earlier amount and form for that concept and interval.
- Use the full year when it ends at the reporting date. At an interim date, add current year to date to the latest annual total and subtract the comparable prior year to date. Both cumulative periods must start at their respective fiscal year boundaries and cover the same number of quarters.
- Alternatively use four adjacent quarters spanning a valid year. A quarter may equal a cumulative amount less the preceding cumulative amount with the same fiscal start. An incomplete chain or ambiguous interval cannot support that calculation. Only additive flows qualify.
- For equipment purchases, interest expense and depreciation, check the sign of every source and each period derived by subtraction. For example, $60 million in first-quarter purchases against $20 million for the entire year implies negative $40 million for the rest of the year. The screener warns and withholds purchases even if adding the next quarter would yield a positive total. Earnings and operating cash flow can be negative.

For example, operating cash flow of $90 million last year, $17 million this first quarter and $45 million in the previous first quarter gives $62 million for the trailing year. Without that $45 million or a complete four-quarter alternative, trailing cash flow stays unavailable.

## Mapping registry v1

The [SEC taxonomy catalog](https://www.sec.gov/data-research/structured-data/taxonomies-schemas/standard-taxonomies/operating-companies) and [FASB definitions](https://xbrl.fasb.org/us-gaap/2026/elts/us-gaap-doc-2026.xml) describe the concepts. All entries below use `us-gaap` unless specified.

| Input | Selection rule |
| --- | --- |
| Total and current balances | Use `Assets`, `Liabilities`, `AssetsCurrent`, `LiabilitiesCurrent` and `CashAndCashEquivalentsAtCarryingValue`. |
| Debt | Add `ShortTermBorrowings` to `LongTermDebt`. The latter can equal `LongTermDebtCurrent` plus `LongTermDebtNoncurrent`. The basis excludes leases. Do not add lease-inclusive aggregates. |
| Intangibles | Use `IntangibleAssetsNetIncludingGoodwill` or `Goodwill` plus `IntangibleAssetsNetExcludingGoodwill`. For debt and intangibles, a reported total must cover every known component and equal their sum when both are present. Negative or conflicting components invalidate the total. |
| Common book | Use `StockholdersEquity` with explicit zero preferred shares outstanding or, absent that count, zero preferred shares issued. Any nonzero or conflicting issued, outstanding or temporary equity observations block common book. Par value cannot establish a preferred claim. |
| Noncontrolling interest | Use `MinorityInterest` or subtract parent equity from `StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest`. An exact zero residual of assets less liabilities less parent equity supports zero. A nonzero residual requires independent confirmation. Negative, conflicting or unreconciled claims block common book and NCAV. |
| Common earnings | Prefer `NetIncomeLossAvailableToCommonStockholdersBasic`. Otherwise subtract a complete trailing series of `PreferredStockDividendsAndOtherAdjustments` from `NetIncomeLoss`. To use unchanged parent earnings, require zero preferred claims at both endpoints and no conflicting or nonzero interim preferred interests, temporary equity or partial adjustments during the year. |
| Consolidated results | Use `ProfitLoss`, `IncomeTaxExpenseBenefit`, `OperatingIncomeLoss` and `InterestExpense`. EBIT starts with consolidated profit plus tax and interest, consistent with [SEC guidance](https://www.sec.gov/rules-regulations/staff-guidance/corporation-finance-interpretations/non-gaap-financial-measures). Adding `DepreciationDepletionAndAmortization` produces a flagged proxy that can include depletion. |
| Cash flows | Subtract `PaymentsToAcquirePropertyPlantAndEquipment` from `NetCashProvidedByUsedInOperatingActivities`. Keep negative operating cash flow. Reject inverted purchase signs, including a negative prior cumulative component. |
| Annual results | Use the latest full year and the assets reported for the day before it began. Positive ROA can be tested with that year's profit and a positive opening balance alone. Year-over-year comparisons require a contiguous prior year. Use its opening assets where needed. Keep total and current liabilities for each year to check the liquidity signal. Annual history is withheld when the latest full year ends more than 280 days before the reporting end. Prefer `RevenueFromContractWithCustomerExcludingAssessedTax`, then `Revenues`, then `SalesRevenueNet`. Use `GrossProfit` or revenue less `CostOfRevenue`. |
| Issuance | Positive `ProceedsFromIssuanceOfCommonStock` indicates issuance. Award the annual no-issuance signal only when both proceeds and `StockIssuedDuringPeriodSharesNewIssues` explicitly equal zero. |

The conservative evidence rules can leave many ratios unavailable. A missing purchase, debt, issuance or preferred stock fact never becomes an inferred zero merely because the tag is absent.

## Shares and corporate actions

Only align shares when the SEC ticker, CIK and exchange identify the issuer's sole active common stock on Massive, with a US listing and USD currency. If the listing is ambiguous, inactive or mismatched, keep the issuer's financial statements and omit aligned shares and split sources. A missing closing price alone does not prevent share alignment for a verified class.

Use the most recent eligible observation from `CommonStockSharesOutstanding` or `dei:EntityCommonStockSharesOutstanding`. The [SEC describes their different dates and potential scaling errors](https://www.sec.gov/newsroom/whats-new/osd-announcement-110520-scaling-errors). Retain the original observation as the first source, then each [split](https://massive.com/docs/rest/stocks/corporate-actions/splits) in date order.

Multiply the observed count by each exact `split_to / split_from` after the observation through the price date. For example, 500 shares before a two-for-one split followed by a one-for-five reverse split become 200 shares. A split on the observation date is already reflected in that observation.

Compare the latest count with every comparable observation from either tag in the verified 550-day history, including earlier observations of the same tag. Resolve amendments first, then adjust each count to the price date. After adjustment, conflicting counts on one date or a difference of 100 times or more from the latest count prevent valuation. A smaller difference of at least 1.25 times triggers a warning and retains the latest count.

An observation cannot be aligned if the split history is unverified, a count or ratio is nonpositive, or split dates are duplicated after the observation. A split after the observation but on or before its filing date could already be reflected in a restated count. Skip such an uncertain older observation in comparisons. If the latest observation cannot be aligned, withhold valuation.

## Validation boundary

All examples and tests use synthetic inputs. Before relying on live screens, compare the selected periods, debt basis, common claims and adjusted shares against the actual filings for a range of issuers. Measure how often the required evidence is missing, especially preferred shares, capital spending and annual issuance. These checks require separate live validation.
