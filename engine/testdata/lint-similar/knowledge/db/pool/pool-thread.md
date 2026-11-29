---
id: pool-thread
title: A maintenance thread keeps the pool alive
summary: A maintenance thread keeps the pool alive.
type: fact
tags: [db, pooling]
status: active
trust: inferred
created: 2026-11-01
updated: 2026-11-01
---
Every app instance opens a connection pool with twenty connections and a maintenance thread that never exits. Really.
