<div align="center">

# TinyLSM

**A SQL database built from scratch in Go on an LSM-tree storage engine.**

Write-ahead logging · SSTables & background compaction · crash recovery · snapshot-isolation transactions · secondary indexes · SQL

![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)
![Tests](https://img.shields.io/badge/tests-go%20test%20.%2F...-brightgreen)
![Platform](https://img.shields.io/badge/platform-Linux%20%7C%20macOS%20%7C%20Windows-lightgrey)

</div>

---

## Why this project

Most applications treat the database as a black box. TinyLSM is my attempt to open the box: every layer, from bytes on disk to SQL text, is written by hand with only the Go standard library (plus `testify` for tests).

The focus is on the problems that make storage systems hard:

- **Durability:** what is on disk after a power failure at *any* instruction?
- **Atomicity:** how do several writes become one all-or-nothing change?
- **Isolation:** how can readers and writers run at the same time without seeing each other?
- **Concurrency:** how can compaction run in the background without blocking or corrupting anything?

## Quick start

```bash
git clone https://github.com/chauhanabhishek07/TinyLSM.git
cd TinyLSM
go test ./...                       # run the test suite
go run ./cmd/tinylsm -dir mydata    # open the SQL shell
```

```text
tinylsm> create table users (id int64, name string, age int64, primary key (id), index (age));
ok
tinylsm> insert into users values (1, 'alice', 30);
ok, 1 row(s) changed
tinylsm> insert into users values (2, 'bob', 25);
ok, 1 row(s) changed
tinylsm> insert into users values (3, 'carol', 41);
ok, 1 row(s) changed
tinylsm> select name, age from users where age >= 30;
name   age
alice  30
carol  41
(2 row(s))
tinylsm> update users set age = age + 1 where id = 1;
ok, 1 row(s) changed
tinylsm> .exit
```

Start the shell again with the same `-dir` and the data is still there.

Using it as a library:

```go
db := &engine.DB{}
db.KV.Options = engine.KVOptions{Dirpath: "mydata", LogShreshold: 1000, AutoCompact: true}
if err := db.Open(); err != nil { log.Fatal(err) }
defer db.Close()

db.Exec("create table t (a int64, b string, primary key (a));")
db.Exec("insert into t values (1, 'hello');")
result, _ := db.Exec("select b from t where a = 1;")
```

## Highlights

| Area | What is implemented |
|---|---|
| **Storage engine** | LSM-tree with a write-ahead log, an in-memory sorted table, immutable SSTables, leveled merging with a configurable growth factor, and tombstones for deletes |
| **Durability** | Checksummed log records with commit marks, `fsync` of files **and** parent directories, torn-write detection, double-buffered atomic metadata |
| **Transactions** | Snapshot isolation (MVCC-style snapshots), optimistic write-write conflict detection, nested transactions so every SQL statement is atomic |
| **Concurrency** | Fine-grained locking (state lock vs. commit lock), a background compaction goroutine woken through channels, graceful shutdown with `sync.WaitGroup` |
| **Relational layer** | Typed schemas, composite primary keys, secondary indexes kept in step with rows, an order-preserving key encoding |
| **SQL** | Hand-written recursive-descent parser, expression evaluator, a small planner that picks the best index for range queries |

## Architecture

```mermaid
flowchart TB
    SQL["SQL text<br/><code>select name from users where age >= 30;</code>"]

    subgraph L1["SQL layer: sql_parser.go, expr.go, sql_exec.go"]
        P["Parser → statement tree"]
        E["Expression evaluator"]
        PL["Planner: pick index, build key range"]
    end

    subgraph L2["Table layer: db.go, row.go, cell.go"]
        T["Rows ⇄ keys & values<br/>Index maintenance"]
    end

    subgraph L3["Transaction layer: kv_tx.go"]
        TX["Snapshots · conflict detection<br/>Nested transactions"]
    end

    subgraph L4["LSM-tree: kv.go, sorted.go, sstable.go"]
        MEM["MemTable<br/>(sorted array, in memory)"]
        SST["SSTable levels<br/>(immutable sorted files)"]
        CMP["Background compaction"]
    end

    subgraph L5["Durability: log.go, metadata.go"]
        WAL["Write-ahead log"]
        META["Double-buffered metadata"]
    end

    DISK[("Files on disk<br/>kv_log · meta0 · meta1 · sstable_N")]

    SQL --> P --> E --> PL --> T --> TX
    TX --> MEM
    TX --> SST
    TX --> WAL
    MEM --> CMP --> SST
    CMP --> META
    WAL --> DISK
    SST --> DISK
    META --> DISK
```

Each layer only talks to the one below it. The key idea is that **the whole database is a single sorted map from bytes to bytes**. Tables, rows and indexes are encoded into that map, and everything above it is built on ordered range scans.

### From rows to keys

```text
key   = table name │ 0x00 │ index number │ column 1 │ column 2 │ … │ 0x00
value = the columns that are not part of the key
```

- **Order-preserving encoding.** Integers are big-endian with the sign bit flipped, so `-2 < -1 < 0 < 1` holds for the raw bytes. Strings are escaped and terminated, so `"ab" < "abc"` and a string can never run into the next column.
- **Indexes are more keys.** Index 0 is the primary key. A secondary index adds one key per row that ends with the primary key columns, which makes it unique and points back to the row.
- **Range queries are key ranges.** `where age >= 30` becomes a scan of the `age` index starting at one key. A condition with only an upper bound scans downward. The planner picks the index that constrains the most columns.
- **Stale entries are skipped.** An index scan checks each entry against the row it points to, so entries from a half-finished change are never returned.

### Write path

```mermaid
sequenceDiagram
    participant C as Client
    participant TX as Transaction
    participant K as KV (commit lock)
    participant L as Log (disk)
    participant M as MemTable

    C->>TX: Set / Del (collected in memory)
    C->>TX: Commit
    TX->>K: check conflicts against history
    K->>K: build the new MemTable (nothing published yet)
    K->>L: write records + commit record, one fsync
    K->>M: swap in the new MemTable
    K-->>C: committed
    Note over L,M: Everything that can fail happens before the log write.<br/>After the fsync, nothing can fail, so log and memory never disagree.
```

### Read path

```mermaid
flowchart LR
    R["Get / Range"] --> U["transaction's own<br/>changes"]
    U -->|miss| M["MemTable<br/>(snapshot copy)"]
    M -->|miss| S0["SSTable, level 0<br/>newest"]
    S0 -->|miss| S1["SSTable, level 1"]
    S1 -->|miss| SN["…oldest level"]
```

The first level that has the key wins. A deletion is stored as a **tombstone** that hides older values, and tombstones are dropped when they reach the last level, where there is nothing left to hide. Range scans use a merge iterator that walks all levels at once and supports both directions.

### Compaction

```mermaid
flowchart LR
    LOG["Log + MemTable<br/>≥ threshold"] -->|flush| N["new SSTable<br/>on top"]
    N --> CHECK{"lower level <<br/>growth × upper?"}
    CHECK -->|yes| MERGE["merge the two levels<br/>into one new SSTable"]
    MERGE --> CHECK
    CHECK -->|no| DONE["done"]
```

Levels must grow by at least `GrowthFactor` (default 2) from top to bottom, so the number of levels stays logarithmic in the data size. A merge writes a **new** file and then switches to it atomically through the metadata store. The old files are deleted only after the last transaction that could still read them has ended.

## Crash safety

Every file is written so that a crash at any point leaves a state the next `Open` can understand.

| File | Mechanism | After a crash |
|---|---|---|
| **`kv_log`** | CRC32 per record. A transaction is its records plus a commit record, made durable with one `fsync` | Only transactions with a commit record are replayed. A torn or corrupt tail is cut off, so new writes follow the last good commit |
| **`meta0` / `meta1`** | The list of SSTables is written to alternating slots, each with a CRC and a version | The valid slot with the larger version wins. A half-written slot is ignored |
| **`sstable_N`** | Written completely and synced *before* the metadata points to it | A file that the metadata does not mention is a leftover and is deleted on open |

Where a compaction can crash, and what happens:

| Crash point | State after restart |
|---|---|
| Writing the new SSTable | Metadata still lists the old files, so the partial file is deleted |
| After the metadata switch, before the log is emptied | The new SSTable is used, and replaying the log on top of it gives the same result |
| After the log is emptied | Everything lives in the SSTable |

<details>
<summary><b>On-disk formats</b></summary>

**Log record**

```text
| crc32 (4) | key length (4) | value length (4) | type (1) | key | value |
```

`type` is `0` for a set, `1` for a delete, `2` for a commit. The CRC covers everything after itself. A record that claims to be longer than the rest of the file is treated as torn, without allocating its claimed size.

**SSTable**

```text
| entry count (8) | offset of entry 0 (8) | offset of entry 1 (8) | … | entry 0 | entry 1 | … |
entry = | key length (4) | value length (4) | deleted flag (1) | key | value |
```

A lookup is a binary search over the offset array, so a file is never loaded whole.

**Metadata slot**

```text
| crc32 | JSON { version, list of SSTable file names } |
```

</details>

## Transactions and concurrency

### Isolation

- **Snapshots.** `NewTX` copies the current MemTable (slice headers only) and the list of SSTables. A commit never modifies a published MemTable, it builds a new one and swaps it in. So a running transaction keeps a stable view without copying any data.
- **Read your own writes.** A transaction collects its changes in a small sorted array that sits on top of the other levels.
- **Optimistic conflict detection.** The KV counts commits and keeps a short history of which keys each commit changed. At commit time, if a key this transaction wrote was also written by a commit after its snapshot, `Commit` fails with `ErrTXConflict`. The first committer wins and the loser retries.
- **No unbounded history.** The history is pruned as soon as no running transaction could conflict with it, and is empty when nothing else is running.
- **Nested transactions.** Every SQL statement runs inside a nested transaction. If it fails midway, only its own changes disappear. If it succeeds, the changes move into the parent, and only the outermost commit touches the disk.

### Locking

| Lock | Protects | Held during |
|---|---|---|
| `mu` | in-memory state: MemTable, level list, running transactions, history | short, memory-only work |
| `commit` | the log, and making commits (and log flushes) one at a time | disk writes and `fsync` |

Starting a transaction takes only `mu`, so **readers are never blocked behind a slow `fsync`**.

### Background compaction and shutdown

A single goroutine sleeps on a channel and is woken by commits. Three details are easy to get wrong:

1. **No deadlock:** the commit signals the compactor *after* releasing its locks. Otherwise a full channel would block the committer while the compactor waits for the committer's lock.
2. **No send on a closed channel:** shutdown uses a separate `closing` channel with `select`, instead of closing the work channel.
3. **Clean shutdown:** `Close` waits on a `sync.WaitGroup` for the compactor and for every open transaction.

## SQL support

```sql
CREATE TABLE t (a INT64, b STRING, PRIMARY KEY (a), INDEX (b));
INSERT INTO t VALUES (1, 'x');
SELECT a * 2, b FROM t WHERE (a, b) >= (1, 'x') AND NOT b = 'y';
UPDATE t SET a = a + 1 WHERE b = 'x';
DELETE FROM t WHERE a >= 10;
```

Types are `int64` and `string`. Expressions support `+ - * /`, comparisons, `AND` / `OR` / `NOT`, unary minus, and tuples such as `(a, b) >= (1, 2)`. The parser is recursive descent with one function per precedence level.

## Testing

Run everything with `go test ./...`. Some of the tests that go beyond happy paths:

- **Log cut at every byte.** A multi-key transaction is written, the log is truncated at each byte offset of it, and the database is reopened. Result: the transaction is there completely or not at all, never partly. The same test runs with a row and its index entries.
- **Randomized merge iterator.** The merged iterator is compared against a simple model, including changes of direction in the middle of a scan.
- **Isolation and conflicts.** Interleaved transactions check snapshot reads, write-write conflicts, read-only transactions that never conflict, and history pruning.
- **Concurrent counters.** Many goroutines increment one counter with retry-on-conflict while background compaction runs. The final value must equal the number of increments.
- **Compaction under readers.** A transaction keeps reading while compaction replaces the files under it, and the replaced files are removed after it ends.

## Design decisions and trade-offs

| Decision | Why | Cost |
|---|---|---|
| **LSM-tree** over a B-tree | Writes are sequential appends, which is fast and simple to make crash-safe | Reads may check several levels, and compaction uses extra IO |
| **Optimistic concurrency** | No lock waiting, no deadlocks, readers never block writers | Conflicting transactions must retry |
| **Swap the MemTable instead of editing it** | Gives snapshots for free without versioning every key | Each commit rebuilds the MemTable, which is bounded by the flush threshold |
| **Commit record + one `fsync` per transaction** | Atomic multi-key commits, and one disk sync instead of one per key | A transaction must fit in memory before it is written |
| **Retire replaced SSTables** | A merge never pulls files out from under a running reader | A long transaction delays file deletion |
| **One Go package** | Tests can check internal invariants directly | Less enforced separation between layers, which is kept by convention |

## Limitations

This is a learning-oriented engine and not production software.

- Snapshot isolation detects **write-write** conflicts only, so write skew is possible. It is weaker than serializable.
- Single process, no network protocol and no replication.
- No joins, aggregates, `ORDER BY` beyond index order, or query optimizer beyond index choice.
- A transaction that is never committed or aborted blocks `Close`, and long transactions keep old data alive.
- Not yet benchmarked, so no performance claims are made.

## Project layout

```text
TinyLSM/
├── cmd/tinylsm/        interactive SQL shell
├── docs/               extra notes
└── engine/             the database (one Go package)
    ├── sql_parser.go       SQL statements and WHERE parsing
    ├── expr.go             expression tree, parser, evaluator
    ├── sql_exec.go         running statements, schema catalog
    ├── db.go               tables, indexes, range scans, DB transactions
    ├── row.go, cell.go     schemas, rows, order-preserving key encoding
    ├── kv_tx.go            transactions, conflicts, snapshots
    ├── kv.go               KV store, open/close, compaction
    ├── sorted.go           sorted array, binary search, merge iterator
    ├── sstable.go          immutable sorted files
    ├── log.go              write-ahead log and record format
    ├── metadata.go         atomic metadata store
    └── fsync_*.go          platform-specific directory sync
```

**Where to start reading:** `engine/kv.go` (the `KV` struct and `Compact`), then `engine/kv_tx.go` (`Commit`), then `engine/db.go` (how a row becomes keys), then `engine/sql_exec.go`.

## Credits

This project follows [*Code a database in 45 steps*](https://trialofcode.org/). The implementation and tests are my own, with these additions: Windows support, recovery from a torn log tail, cleanup of files left by a failed compaction, retirement of replaced SSTables until readers finish, protection against oversized length fields in corrupt records, and stricter input validation.