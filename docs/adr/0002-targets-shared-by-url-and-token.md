# Share a Target between Sinks with the same URL and token

A **Page Event** that matches several **Sinks** with the same URL must reach that URL only once, even if the **Sinks** belong to different **Tenants**. We deduplicate on the pair of URL and token, not on the URL alone: otherwise a **Tenant** could register another **Tenant**'s URL with a wrong token and disrupt its delivery.

## Consequences

- A URL registered with two different tokens is two **Targets** and can receive the same **Page Event** twice.
- **Targets** cross the boundary between **Tenants**, so nothing shown to a **Tenant** may reveal that a **Target** is shared.
