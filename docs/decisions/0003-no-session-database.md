# 0003. No database for sessions

Date: 2026-12-20. Status: accepted. Supersedes the PostgreSQL session note in 0002's addendum.

## Decision
Sessions live in Agent Runtime on Google Cloud and in memory elsewhere. There is no PostgreSQL backend and no `SESSION_DATABASE_URL`.

## Why
An investigation is short and its result is the report, not the chat. ECS and EKS run one replica by design, and AgentCore keeps state per session. A database adds a driver, an ORM, a service to run and secure, and a code path nobody exercises.

## Consequences
- A restart loses open chats and any pending write-tool confirmation. Start a new investigation.
- Do not run more than one replica behind a load balancer unless sessions are sticky. Revisit this ADR if long-lived conversations or high availability become requirements.
