# Pellet purchases, stock and consumption — design

Agreed with the owner on 2026-12-10 (Q1–Q9, all recommendations accepted).

## Goal

Know how many pellets the stove burns over time, what that costs, and how
long the bags left will last. Record pellet purchases with their invoice.

## Sources

- **Estimate:** `day_stats.kg`, from the bridge's `kg_total` counter. Daily,
  but based on nominal feed rates, and only since the logbook was installed.
- **Reality:** pellet purchases and bag counts ("N unopened bags left").
  The HA refill buttons are not used: the owner does not press them.

## Rules

- A count is the stock at the **end** of its day, unopened bags only. One
  count per day; a second one replaces the first. A delivery on the day of a
  count is already in that count.
- Between two counts: `real = first + deliveries − second`. The correction is
  `real / estimate`. It applies to the days between the two counts and to the
  days after, until the next correction. Days before the first one are not
  corrected.
- At least **10 bags** must have been burnt; a shorter interval is extended to
  the next count, so frequent counts are never wasted.
- No correction when the interval starts before the logbook's first day, when
  `real` is negative, or when the ratio is outside 0.5–2. A negative or
  implausible result is shown as a miscount or a missing purchase.
- Stock now = latest count + later deliveries − corrected kg since.
- Days left = stock ÷ average of the last 14 full days (at least 3 known).
- Cost of a day = its kg × the price per kg of the latest delivery on or
  before it (the first delivery for older days).
- Season = 1 July to 30 June. Its consumption is, in order: the sum of
  corrected days when the logbook covers it all; the difference between two
  counts taken from May to September at both ends; the partial sum, shown as
  such; otherwise unknown, and only "bought" is shown.

## Data (migration 003)

`pellet_purchase` (one entry of type `pellets` each: supplier, brand, bags,
kg per bag, invoice number, total) and `pellet_count` (day, bags, kg per bag).
The entry owns the date and notes; the purchase owns the type and cost.

## UI

- **Pellets** tab: stock in bags and days, pace, cost per day, correction,
  30-day and 12-month charts, seasons, counts, purchases. On phones *Settings*
  moves from the bottom bar to the top bar.
- **Purchase form:** delivery date, supplier, brand, bags, kg per bag, total
  paid, invoice number, notes, file. Supplier, brand and bag size come from
  the last purchase. Invoices are attached, not read: the supplier sends scans.
- **Costs:** *Upkeep and parts* and *Pellets* are separate; the yearly chart
  shows upkeep only.

## Alert

One Gotify message when less than 14 days are left, once per purchase. It is
re-armed when the stock is back above 21 days, so a corrected miscount does not
silence the next real alert.
