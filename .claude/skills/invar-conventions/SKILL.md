---
name: invar-conventions
description: Query and enforce repository architecture invariants, progressive Playbooks, PatternPack variants/slots, and coding conventions via Invar.
---

# Invar Conventions & Architecture Skill

1. Call `invar_arch_map` with your target directory path before creating or modifying packages.
2. Read auto-triggered ConventionCards via `invar_convention`, and pass `playbook` whenever a listed Playbook's `whenToRead` applies.
3. When adding a new resource, controller, config, or adapter, inspect `invar_pattern_explain` (`decisionContract`, `variants`, `actions`), scaffold via `invar_new`, and fill `fillSlots`.
4. Before finishing, run `invar_verify` (`profile: "task"`) and confirm `status == "PASS"`.
