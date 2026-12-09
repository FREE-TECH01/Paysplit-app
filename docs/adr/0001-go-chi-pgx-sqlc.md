# Go, Chi, pgx, sqlc, and PostgreSQL for the API

We are building the PaySplit backend in Go with Chi for routing, pgx for PostgreSQL access, sqlc for typed SQL, golang-migrate for migrations, and OpenAPI as the contract. Go gives us a small deployable binary, explicit concurrency for the scheduler and webhook workers, and predictable performance; sqlc keeps money queries in reviewed SQL rather than an ORM, which matters for ledger correctness. The cost is more boilerplate than a batteries-included framework, accepted for a three-day build with a small surface.

## Considered Options

- **TypeScript + NestJS + Prisma**: faster scaffolding and generated Swagger, but heavier runtime and less explicit SQL for the ledger.
- **TypeScript + Fastify + Prisma**: leaner, but still an ORM between the code and the money queries.
- **Python + FastAPI**: fast to build, but a second runtime and weaker compile-time guarantees around money paths.
