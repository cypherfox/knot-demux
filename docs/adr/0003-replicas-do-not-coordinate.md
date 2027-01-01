# Let every replica connect to every Target without coordination

Each knot-demux replica opens its own connection to every **Target** and forwards only the **Page Events** it received itself. Knot sends each event on exactly one connection, so replicas produce no duplicates without a leader, a message bus or shared delivery state. Knot's own pods behave the same way, so receivers must already accept several connections.

## Considered Options

- **A single active replica**: fewer connections, but events are lost during every failover.
- **A message bus with one delivering replica per Target**: fewer connections, at the price of another component and ownership handover.

## Consequences

- The number of outgoing connections is replicas × **Targets**.
- Receivers see no defined order between events from different replicas.
