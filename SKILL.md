---
name: pg-bank-embeddings
description: Work on the bank transaction search and categorization project while protecting personal transaction data.
---

# Project guidance

- Never read transaction data from the original database or personal transaction exports. Do not include personal transaction information in documentation, screenshots, examples, or commits.
- Test database changes with a separate PostgreSQL test database populated only with fictional data. Verify the connection targets the test database before running the application, migrations, or tests that access it.
- Make application database schema changes through the project's ORM and migration code, rather than manual SQL commands against the database.
- Use fictional transactions for examples and screenshots. If a screenshot uses simulated embeddings, say so in its accompanying description.
