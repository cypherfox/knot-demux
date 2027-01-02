# knot-demux

knot-demux receives the page update events of one Knot instance and passes them on to the receivers that its tenants have registered.

## Language

### Tenancy

**Tenant**:
A group of users that owns **Sinks** and shares access to them. It is unrelated to Knot's "workspace".
_Avoid_: Workspace, organization, team

**Member**:
A user who belongs to a **Tenant**.

**Admin**:
A **Member** who may also delete the **Tenant** and manage its **Members** and **Invitations**.
_Avoid_: Owner

**Invitation**:
An **Admin**'s offer to the holder of an email address to become a **Member** of a **Tenant**.

**API Token**:
A secret with which a script manages the **Sinks** of one **Tenant** on behalf of the **Member** who created it. Not to be confused with a **Sink**'s token, which its receiver checks.
_Avoid_: API key, access token

**Audit Log**:
The record of who changed what in a **Tenant** during the last 90 days, for its **Admins**. Not to be confused with the log output that operators read.
_Avoid_: History, activity

### Forwarding

**Upstream**:
The Knot instance whose events knot-demux receives.
_Avoid_: Source, server

**Page Event**:
A notice from the **Upstream** that one page changed, naming the page and the kind of change but not its content.
_Avoid_: Update, notification, message

**Sink**:
A receiver registered by exactly one **Tenant**: a URL, an optional token and a set of **Subscriptions**.
_Avoid_: Hook, webhook, endpoint

**Subscription**:
The selection of one page in a **Sink**, either alone or with its whole subtree as it stands when a **Page Event** arrives.
_Avoid_: Registration, watch

**Paused**:
Said of a **Subscription** that brings no events at the moment, because the **Member** who added it can't currently see its page in the **Upstream**, or is no longer a **Member**. Another **Member** who sees the page can take it over.
_Avoid_: Disabled, inactive, broken

**Target**:
A distinct pair of URL and token to which knot-demux delivers. **Sinks** with the same pair share one **Target**, even across **Tenants**.
_Avoid_: Destination, connection
