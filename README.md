# Resilient Hospital

DevFest Algiers 2026, Challenge 01. A hospital system that keeps working when the network fails, and lets hospitals share patient records without a central server.

**Status:** planning. No application code yet.

- What we build: [hospital-specifications](https://github.com/Devfest-alger/hospital-specifications)
- How we work: [CONTRIBUTING.md](CONTRIBUTING.md)
- Plan: the milestones and issues of this repository

## Milestones

1. **Core 1: hospitals talk over Nebula.** Three hospitals exchange a message and recover from an outage.
2. **Core 2: secure exchange.** Records are sealed, access is checked, attacks fail.
3. **Hardening.** Key recovery and rotation, quotas, mutual TLS inside Nebula.
