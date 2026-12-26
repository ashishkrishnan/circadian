# Power figures

If you already run Prometheus, give `observe.prometheus` its address and
each node a `watts_query`; the Power page then shows measured watts, energy
and cost. Without it, the `watts` typed into a node are used, or the
reading of a metering smart plug. These figures are for display only. The
decision to shut down never depends on Prometheus, which is usually on a
node that goes down during the outage.

The other direction works too: scrape `/metrics` (with an API token, or
`serve -metrics-public`) for `circadian_*` series about power groups, nodes
and runs.
