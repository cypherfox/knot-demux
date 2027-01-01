# Read Knot pages with per-user API keys instead of OAuth

Pages must be read with the permissions of the individual user, ideally through an OAuth flow. Knot's API accepts only its own `knot_…` API keys or a browser session cookie, and ignores other bearer tokens, so each user gives knot-demux a read-only Knot API key. Access to Knot sits behind an interface, so that IdP access tokens can replace the keys if Knot learns to accept them.

## Considered Options

- **Add OAuth support to Knot first**: the preferred end state, but it would block the first version on another project.
- **One bot key for all users**: simpler, but it shows every user what the bot can see, not what they can see.

## Consequences

- Keys of SSO users expire after at most 90 days, so **Subscriptions** pause unless the user renews the key.
- Knot sends no event when permissions change, so lost access is noticed only at the next periodic refresh.
