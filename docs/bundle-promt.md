# Implement atomic Bundle Transactions in GoQuorum

## 1. Objective

Implement a new transaction type called `BundleTx` in the existing GoQuorum codebase.

A Bundle Transaction is a signed transaction envelope containing an ordered list of independently signed Ethereum transactions and their associated execution flags.

The bundle must provide atomic execution at the blockchain protocol level without requiring any changes to existing smart contracts.

The target environment is a trusted private GoQuorum blockchain network using Raft consensus.

The implementation must preserve existing Ethereum transaction execution semantics wherever possible and minimize changes to the existing GoQuorum architecture.

## 2. General instructions

Before implementing:

- Inspect the repository and identify the current GoQuorum version.
- Inspect existing custom modifications and transaction types.
- Inspect the current transaction encoding, signing, validation, execution, mining, RPC, and receipt processing mechanisms.
- Inspect StateDB copying, snapshots, journaling, finalization, and commit mechanisms.
- Identify all transaction execution and replay paths.
- Follow existing repository conventions and code style.
- Reuse existing implementations wherever possible.
- Preserve backward compatibility with existing transaction types.
- Do not introduce unrelated refactoring.
- Do not introduce unnecessary external dependencies.
- Do not modify the EVM or Raft consensus unless strictly necessary.
- Do not overwrite or revert existing custom modifications unrelated to this task.

Prepare an implementation plan and then implement the complete functionality.

Do not stop after producing the implementation plan.

Do not provide pseudocode instead of a working implementation.

## 3. Core functional requirements

The Bundle Transaction must satisfy the following requirements:

1. A bundle contains an ordered, non-empty list of signed Ethereum transactions.
2. Each inner transaction has an associated execution flags field.
3. The envelope itself is independently signed.
4. Inner transactions may have different senders.
5. The envelope sender may also be a sender of one or more inner transactions.
6. Inner transactions must execute sequentially in their original order.
7. All inner transactions must execute within the same block.
8. No external transaction may execute between inner transactions.
9. If any inner transaction fails, all execution-related state changes made by the bundle must be reverted.
10. Execution must stop immediately after the first failed inner transaction.
11. The envelope sender's nonce must be consumed regardless of the execution result.
12. The nonce of every inner transaction must be consumed regardless of the execution result.
13. Nonces must also be consumed for inner transactions that were not executed because an earlier transaction failed.
14. Invalid bundles must not consume any nonces.
15. Nested Bundle Transactions are prohibited.
16. Inner transactions are ordinary signed Ethereum transactions and may be submitted and executed independently.
17. Only the envelope is stored as a top-level transaction in the block.
18. Only the envelope is indexed.
19. Only one consensus receipt is generated per bundle.
20. Existing smart contracts must remain unaware of bundle execution.
21. Each inner transaction must preserve its original sender, nonce, value, calldata, and normal EVM execution semantics.
22. Monetary gas payment is not required.
23. EVM gas accounting and block gas limits must remain functional.
24. All consensus-relevant behavior must be deterministic.
25. All execution flags must be zero in the initial implementation.

## 4. Transaction type

Introduce a new EIP-2718 compatible transaction type, provided that the existing repository supports typed transactions.

Suggested transaction type identifier:

```go
const BundleTxType = 0x7e
```

Inspect all existing transaction type identifiers, including custom transaction types, before selecting the final identifier.

Avoid collisions.

### Bundle item

Each inner transaction must be represented by a wrapper containing execution flags and the original signed transaction.

```go
type BundleTxItem struct {
    Flags uint64
    Tx    *Transaction
}
```

### Bundle transaction

Suggested structure:

```go
type BundleTx struct {
    ChainID      *big.Int
    Nonce        uint64
    Gas          uint64
    Transactions []BundleTxItem

    V *big.Int
    R *big.Int
    S *big.Int
}
```

Adapt the exact structure to the existing `TxData` interface and repository conventions.

Requirements:

- The envelope must not represent an EVM call.
- The envelope must not transfer value.
- The envelope must not create a contract.
- The envelope gas price must be zero.
- The envelope must contain the complete signed inner transactions.
- The envelope signature must cover the chain ID, transaction type, nonce, gas limit, execution flags, and ordered list of signed inner transactions.
- Modifying, removing, adding, or reordering inner transactions must invalidate the envelope signature.
- Modifying execution flags must invalidate the envelope signature.
- The original inner transaction hash and signature must remain unchanged.
- Inner transactions must remain independently executable.
- Implement copying according to existing transaction implementation conventions.
- Preserve transaction immutability.
- Ensure cached transaction hash, sender, and size remain correct.
- Do not expose mutable internal bundle items through accessors in a way that invalidates transaction caches.

If the transaction interfaces require gas price, gas fee cap, gas tip cap, destination, value, or calldata accessors, implement them consistently with bundle semantics.

Implement all necessary support for:

- Binary encoding and decoding.
- RLP encoding and decoding.
- Typed transaction encoding.
- Transaction hashing.
- Signing hash calculation.
- Sender recovery.
- Transaction signing.
- JSON encoding and decoding.
- Transaction size calculation.
- Transaction accessors.
- Transaction copying.

Ensure that blocks containing mixed regular and bundle transactions can be encoded, decoded, propagated, and persisted correctly.

## 5. Inner transaction execution flags

Execution flags are reserved for future extensions to bundle execution semantics.

Flags belong to `BundleTxItem`, not to the underlying Ethereum transaction.

The flags field must be represented as a `uint64` bitmask.

Suggested constants:

```go
const (
    BundleTxFlagNone         uint64 = 0
    BundleTxFlagAllowFailure uint64 = 1 << 0
)
```

Reserve bit 0 for future `AllowFailure` functionality.

Do not implement `AllowFailure` behavior in this task.

For the initial implementation, no execution flags are supported.

```go
const SupportedBundleTxFlags uint64 = 0
```

Reject any item containing unsupported flags.

```go
if item.Flags &^ SupportedBundleTxFlags != 0 {
    return ErrUnsupportedBundleTxFlags
}
```

Requirements:

- All execution flags must be zero in the initial implementation.
- Reject any non-zero flags value.
- Do not silently ignore unsupported flags.
- Validate flags for every bundle item before execution starts.
- Include flags in canonical bundle encoding.
- Include flags in the envelope transaction hash.
- Include flags in the envelope signing hash.
- Preserve flags during copying and serialization.
- Expose flags in the JSON and RPC representation of bundle items.
- Do not modify the original inner transaction hash or signature.
- Do not introduce additional flags at the envelope level.

A bundle containing unsupported flags is invalid.

Such a bundle must not:

- Modify StateDB.
- Consume any nonces.
- Consume block gas.
- Execute any inner transactions.
- Generate a receipt.

Future execution flags must be activated through explicit block-based consensus rules.

Do not enable future flags by simply changing a global supported-flags constant without considering historical block replay.

The future design may support an `AllowFailure` flag that allows a particular inner transaction to fail without reverting the entire bundle.

However, this behavior must not be implemented or accepted in the current task.

## 6. Bundle validation

Separate bundle validation from bundle execution.

All structural, signature, nonce, and flags validations must be completed before executing the first inner transaction.

### 6.1 Structural validation

Reject bundles containing:

- An empty transaction list.
- Nil inner transactions.
- Nested Bundle Transactions.
- Unsupported inner transaction types.
- Unsupported execution flags.
- Invalid transaction encoding.
- Invalid signatures.
- Invalid chain IDs.
- Invalid transaction gas limits.
- Invalid intrinsic gas.
- Excessive transaction count.
- Excessive encoded transaction size.
- Gas limit overflow.
- Nonce overflow.

Use explicit limits to prevent resource exhaustion.

Suggested initial maximum number of inner transactions:

```go
const MaxBundleTransactions = 32
```

Reuse existing transaction size limits where possible.

Ensure that decoding itself cannot cause excessive allocation or unbounded processing before validation.

### 6.2 Supported inner transaction types

Support standard public Ethereum transaction types that are already supported by the current chain configuration.

Do not support the following in the initial implementation:

- Nested Bundle Transactions.
- GoQuorum private transactions.
- Privacy marker transactions.
- Transaction types requiring private state.
- Transaction types requiring external privacy manager interactions.
- Unsupported custom transaction types.

Use explicit inner transaction type validation.

Do not assume that every transaction type except `BundleTxType` can safely execute inside a bundle.

### 6.3 Signature validation

Validate the envelope signature and every inner transaction signature.

Use the existing signer implementation appropriate for the active chain configuration and transaction type.

Preserve standard signature validation rules.

Do not introduce a special signature scheme for inner transactions.

Do not bind inner transaction signatures to the envelope.

Inner transactions must remain independently executable.

### 6.4 Nonce validation

Validate the nonce sequence of the entire bundle against the current StateDB.

Validation order:

1. Envelope transaction.
2. First inner transaction.
3. Second inner transaction.
4. Remaining inner transactions in their original order.

Maintain an in-memory map of expected nonces:

```go
map[common.Address]uint64
```

For each transaction:

1. Recover the sender.
2. Obtain the expected nonce from the temporary map or StateDB.
3. Require the transaction nonce to equal the expected nonce.
4. Check for nonce overflow.
5. Increment the expected nonce.
6. Store the new expected nonce in the map.

Example:

```text
Initial state:

A.nonce = 10
B.nonce = 20
C.nonce = 30

Bundle:
    Envelope: Sender A, nonce 10

    Inner Tx 1: Sender B, nonce 20
    Inner Tx 2: Sender A, nonce 11
    Inner Tx 3: Sender B, nonce 21
    Inner Tx 4: Sender C, nonce 30

Final consumed nonces:

A.nonce = 12
B.nonce = 22
C.nonce = 31
```

Validate all nonces before execution, including nonces of transactions that might never execute.

Do not modify StateDB during validation.

Do not validate all inner transaction balances against the initial state, because an earlier inner transaction may transfer funds to a later transaction sender.

### 6.5 Validation result

Suggested structure:

```go
type ValidatedBundle struct {
    Sender       common.Address
    Transactions []ValidatedBundleItem
    FinalNonces  map[common.Address]uint64
}

type ValidatedBundleItem struct {
    Tx     *types.Transaction
    Sender common.Address
    Flags  uint64
}
```

Adapt these structures if necessary.

Avoid unnecessary repeated signature recovery and nonce calculation.

The validation result must not modify the original transaction or expose mutable transaction internals.

## 7. Atomic execution

Implement a dedicated bundle execution path.

Suggested file:

```text
core/bundle_processor.go
```

Suggested responsibilities:

```go
ValidateBundle(...)
ExecuteBundle(...)
ApplyBundle(...)
```

The implementation must reuse standard transaction execution mechanisms as much as possible.

### 7.1 StateDB isolation

Do not assume that a single StateDB snapshot remains valid across multiple calls to `ApplyTransaction`.

Standard transaction finalization may clear the journal and invalidate existing snapshots.

Inspect the actual implementation in this repository.

The preferred initial approach is to execute the bundle using an isolated copy of StateDB.

Use `StateDB.Copy()` or another equivalent isolation mechanism if the current StateDB implementation supports it correctly.

Prefer correctness over premature optimization.

### 7.2 Execution algorithm

Implement the following algorithm:

1. Validate the entire bundle.
2. Calculate the final consumed nonces of every sender.
3. Create an isolated working state.
4. Increment the envelope sender's nonce in the working state.
5. Execute each inner transaction sequentially using normal Ethereum transaction execution.
6. Preserve normal per-transaction EVM initialization and finalization semantics.
7. Stop immediately after the first execution failure.
8. If all inner transactions succeed, accept the working state.
9. If any inner transaction fails, discard all execution-related changes in the working state.
10. On failure, apply the precomputed final consumed nonces to the original state.
11. Finalize the accepted state correctly.
12. Produce exactly one receipt for the envelope.

Do not increment all inner transaction nonces before execution.

Doing so would interfere with standard transaction nonce validation and contract creation address derivation.

On successful execution, allow standard transaction execution to consume inner transaction nonces.

On failed execution, explicitly apply the precomputed final nonce values for every participant.

Do not overwrite legitimate additional nonce changes caused by successful EVM execution with the precomputed nonce map.

Inspect and document any supported EVM behavior that may modify a participating sender's nonce between inner transactions.

### 7.3 Successful execution

If all inner transactions succeed:

- Preserve all execution-related state changes.
- Preserve all consumed nonces.
- Preserve all generated logs.
- Preserve gas usage.
- Return a successful bundle receipt.
- Continue processing subsequent top-level transactions using the accepted working state.

### 7.4 Failed execution

If any inner transaction fails:

- Stop execution immediately.
- Discard the working state.
- Revert all execution-related state changes.
- Discard all logs generated by the bundle.
- Apply the final consumed nonces for all participants to the original state.
- Preserve gas already consumed.
- Return a failed bundle receipt.
- Continue processing subsequent top-level transactions using the original state with updated nonces.

All inner transaction nonces must be consumed, including transactions that were never executed.

### 7.5 State isolation requirements

Ensure that failed bundles revert:

- Account balance changes.
- Contract storage changes.
- Contract creation.
- Contract code changes.
- Account creation and deletion caused by execution.
- SELFDESTRUCT effects.
- Logs and events.
- Execution-related nonce changes, except required transaction nonce consumption.
- Other consensus-relevant state changes.

Preserve all changes and logs belonging to transactions executed before the bundle in the same block.

Ensure that isolated StateDB instances correctly preserve:

- Existing dirty state.
- Pending state changes.
- Trie-related state.
- Logs from preceding transactions.
- Preimages where applicable.
- Other GoQuorum-specific state extensions.

Preserve normal transaction boundaries for:

- Refund counters.
- Access lists.
- Transient execution state.
- Account finalization.
- Other supported hard-fork-specific execution semantics.

### 7.6 Accepting the working state

Correctly integrate the accepted working state into both block production and block processing.

Simply assigning a copied StateDB to a local pointer is not sufficient.

Inspect all callers and ensure that subsequent transactions, consensus finalization, state root calculation, state commit, and block validation use the accepted state.

Inspect the miner's existing snapshot and revert mechanisms.

Ensure that StateDB replacement does not leave:

- Invalid snapshot identifiers.
- Stale StateDB references.
- Lost state changes.
- Lost logs.
- Incorrect trie state.
- Incorrect state roots.

Do not introduce a shallow StateDB assignment that copies synchronization primitives or unsafe internal references.

Choose the safest integration approach for the actual repository architecture.

## 8. Error classification

Distinguish between three categories:

1. Invalid bundle.
2. Valid bundle with execution failure.
3. Internal processing error.

Do not classify every error returned by `ApplyTransaction` as a valid bundle execution failure.

### 8.1 Invalid bundle

Examples:

- Invalid envelope signature.
- Invalid inner transaction signature.
- Invalid chain ID.
- Invalid nonce.
- Nested bundle.
- Unsupported transaction type.
- Unsupported execution flags.
- Invalid intrinsic gas.
- Invalid bundle structure.
- Exceeded static transaction limits.
- Insufficient envelope gas limit.

Required behavior:

- Reject the bundle.
- Do not execute inner transactions.
- Do not modify StateDB.
- Do not consume any nonce.
- Do not consume block gas.
- Do not generate a receipt.
- Reject the block if such a bundle is encountered during consensus block verification.

### 8.2 Execution failure

Examples:

- EVM REVERT.
- EVM out of gas.
- Invalid opcode.
- Contract execution failure.
- Insufficient balance for an inner value transfer at the moment of execution.
- Other deterministic execution failures explicitly classified by the implementation.

Required behavior:

- Include the envelope in the block.
- Return a failed bundle receipt.
- Revert all execution-related state changes.
- Consume all envelope and inner transaction nonces.
- Do not include any bundle logs.
- Do not execute subsequent inner transactions.
- Account for gas actually consumed.

A valid bundle with an execution failure must not make the block invalid.

### 8.3 Internal processing error

Examples:

- Database errors.
- State corruption.
- Unexpected implementation errors.
- Unsupported internal state transitions.

Such errors must not be silently converted into failed bundle receipts.

Propagate internal errors appropriately and preserve node and consensus correctness.

Explicitly document and test error classification.

## 9. Gas handling

The target network is a trusted private GoQuorum network.

Monetary gas payment is not required.

However, gas accounting and execution limits must remain functional.

Requirements:

- The envelope gas price must be zero.
- Do not charge the envelope sender for gas.
- Do not charge inner transaction senders for gas during bundle execution.
- Do not reward the coinbase or burn fees as a consequence of bundle execution.
- Preserve existing gas-free transaction behavior in the repository.
- Do not change gas payment semantics for standalone regular transactions.
- Preserve normal EVM gas consumption.
- Preserve each inner transaction's gas limit.
- Preserve block gas limits.
- Prevent integer overflow during gas calculations.

Use the existing GoQuorum zero-gas-price mechanism wherever possible.

Inspect the active chain configuration and existing fee-related rules.

For bundle execution, either reject unsupported fee configurations or implement an explicitly isolated fee-free execution path.

Do not mutate signed inner transactions to change their gas price or fee fields.

### 9.1 Envelope gas limit

The envelope gas limit must cover:

- Bundle processing overhead, if applicable.
- The gas limits of all inner transactions.

Use a deterministic gas policy.

Suggested initial policy:

```text
bundle.Gas >= bundleOverhead + sum(innerTx.Gas)
```

Any bundle overhead must be explicitly defined and deterministic.

Do not introduce an arbitrary gas cost without documenting it.

Before execution, ensure that the block has enough remaining gas capacity for the envelope.

### 9.2 Gas accounting

Account for:

- Actual gas consumed by attempted inner transactions.
- Defined bundle overhead.

Requirements:

- Inner transactions that were never executed must not consume execution gas.
- Failed execution must not revert gas already consumed.
- Do not double-count gas between the envelope and inner transactions.
- Keep temporary gas accounting isolated until the bundle is classified as valid for inclusion.
- Restore unused reserved gas to the block gas pool.
- Update block cumulative gas usage exactly once per bundle.
- An invalid bundle must not change block gas accounting.

Ensure that gas accounting remains correct when a deterministic execution error occurs before an inner transaction enters the EVM.

Document the gas consumption policy for such errors.

## 10. Receipts and logs

Generate exactly one standard consensus receipt for the envelope.

Do not generate separate consensus receipts for inner transactions.

### 10.1 Receipt requirements

- Receipt type must correspond to `BundleTxType`.
- Receipt transaction hash must be the envelope hash.
- Receipt transaction index must be the envelope index in the block.
- Receipt gas used must reflect actual bundle gas consumption.
- Receipt cumulative gas used must be consistent with block gas accounting.
- Receipt status must be successful only if every inner transaction succeeds.
- Receipt status must be failed if any inner transaction fails.
- Envelope contract address must be empty or zero.
- Successful bundles must contain all logs generated by inner transactions in execution order.
- Failed bundles must contain no logs.

The initial implementation must not introduce custom consensus receipt fields for individual inner transaction results.

### 10.2 Log metadata

All logs generated by successful bundles must use:

```text
TxHash  = envelope transaction hash
TxIndex = envelope transaction index
```

Preserve:

- Log address.
- Topics.
- Data.
- Execution order.
- Block-wide sequential log indexes.

Ensure that logs emitted by multiple inner transactions are not duplicated or overwritten.

Handle repeated inner transaction execution contexts carefully when using StateDB log APIs.

Ensure that:

- Receipt bloom filters are correct.
- Receipt roots are correct.
- Block logs bloom is correct.
- Existing log filtering methods continue to work.

Do not introduce persistent inner receipt storage.

## 11. Block storage and transaction indexing

Only the envelope is a top-level blockchain transaction.

Inner transactions and their execution flags are serialized as part of the envelope payload.

Requirements:

- Include only the envelope in the block transaction list.
- Include only the envelope in the transaction trie.
- Include only the envelope receipt in the receipt trie.
- Create only the standard transaction lookup entry for the envelope.
- Do not create lookup entries for inner transactions.
- Do not introduce a separate inner transaction index.
- Do not introduce additional rawdb tables for inner transactions.
- Do not persist inner transactions separately.

Example:

```text
Block:
    [0] RegularTx

    [1] BundleTx
        [0] BundleTxItem
            Flags = 0
            Tx = InnerTx1

        [1] BundleTxItem
            Flags = 0
            Tx = InnerTx2

        [2] BundleTxItem
            Flags = 0
            Tx = InnerTx3

    [2] RegularTx
```

The block contains:

```text
Top-level transactions: 3
Consensus receipts:     3
Transaction trie items: 3
Receipt trie items:     3
```

The block transaction count RPC methods must return three.

An inner transaction hash must not be resolvable through the normal blockchain transaction index unless that transaction was independently included in a block as a regular transaction.

Reuse existing transaction indexing, block storage, rollback, and database maintenance mechanisms.

Avoid modifying rawdb unless strictly necessary for compatibility with the new transaction type.

## 12. TxPool integration

Reuse the existing TxPool architecture.

The bundle must be stored as a single transaction belonging to the envelope sender.

Inner transactions must not be automatically added to TxPool.

Example:

```text
pending[envelopeSender][envelopeNonce] = bundle
```

### 12.1 Admission validation

Implement bundle-specific TxPool validation.

Check:

- Envelope signature.
- Inner transaction signatures.
- Supported transaction types.
- Nested bundle prohibition.
- Execution flags.
- Transaction size.
- Transaction count.
- Gas restrictions.
- Other static bundle requirements.

Preserve existing pending and queued semantics for the envelope sender wherever possible.

Do not require every inner transaction nonce to equal the current state during TxPool admission if this would incorrectly reject bundles that may become valid after preceding transactions are included.

However, permanently stale nonce sequences should be rejected or removed when they can be reliably identified.

### 12.2 Execution-time validation

Perform strict nonce validation against the actual execution state immediately before block inclusion.

A bundle may become stale because:

- An inner transaction was independently executed.
- Another regular transaction consumed a required nonce.
- Another bundle consumed a required nonce.

Example:

```text
State:

A.nonce = 10
B.nonce = 20

Bundle:
    Envelope: A, nonce 10
    Inner Tx: B, nonce 20

Regular transaction:
    B, nonce 20
```

If the regular transaction is included first:

```text
B.nonce = 21

The bundle is invalid.
```

If the bundle is included first:

```text
A.nonce = 11
B.nonce = 21

The regular transaction becomes invalid.
```

This also applies when the bundle execution fails.

This behavior is expected.

### 12.3 TxPool maintenance

Ensure that:

- Permanently stale bundles do not remain in TxPool indefinitely.
- Invalid bundles do not repeatedly prevent block production.
- Temporarily unavailable bundles are distinguished from permanently invalid bundles.
- TxPool reset correctly observes nonces consumed by inner transactions.
- Regular transactions invalidated by bundle execution are removed correctly.
- Existing transaction replacement rules are preserved where applicable.
- Existing zero-gas-price transaction behavior is preserved.

Do not introduce a multi-account nonce reservation mechanism.

Do not introduce a separate bundle dependency scheduler in the initial implementation.

Do not automatically reserve inner transaction nonces on bundle admission.

Inspect whether inner nonce dependencies require special treatment during:

- TxPool reset.
- Promotion.
- Demotion.
- Transaction removal.
- Miner transaction selection.

Implement only the changes necessary for correctness.

## 13. Block production and verification

Integrate bundle execution into:

- The miner or block producer.
- StateProcessor.
- Block insertion and verification.
- Transaction replay paths.
- State reconstruction paths where applicable.
- State prefetching paths where applicable.

Block production and block verification must use the same consensus execution implementation.

Do not duplicate bundle execution logic between the miner and StateProcessor.

A valid block containing bundles must produce identical results on every node, including:

- State root.
- Transaction root.
- Receipts root.
- Logs bloom.
- Gas used.
- Account nonces.
- Account balances.
- Contract storage.

A valid bundle with a failed execution result must not make the block invalid.

A structurally invalid bundle included in a block must make that block invalid.

Ensure that regular transactions executed after a bundle observe the correct accepted state.

Inspect existing transaction tracing, debugging, and replay APIs.

At minimum, unsupported tracing operations must fail explicitly rather than panic or return misleading results.

Do not allow unsupported execution paths to interpret a bundle envelope as an ordinary contract creation or value transfer transaction.

## 14. RPC integration

Support submission through the standard RPC method:

```text
eth_sendRawTransaction
```

Do not require a separate bundle submission RPC.

Extend transaction JSON serialization and RPC formatting to expose bundle items and execution flags.

Suggested JSON representation:

```json
{
  "hash": "0xbundleHash",
  "type": "0x7e",
  "chainId": "0x1",
  "from": "0xenvelopeSender",
  "nonce": "0xa",
  "gas": "0x100000",
  "gasPrice": "0x0",
  "value": "0x0",
  "to": null,
  "transactions": [
    {
      "flags": "0x0",
      "transaction": {
        "hash": "0xinnerHash1",
        "from": "0xsender1",
        "to": "0xcontract1",
        "nonce": "0x14",
        "gas": "0x10000",
        "value": "0x0",
        "input": "0x..."
      }
    },
    {
      "flags": "0x0",
      "transaction": {
        "hash": "0xinnerHash2",
        "from": "0xsender2",
        "to": "0xcontract2",
        "nonce": "0x1e",
        "gas": "0x10000",
        "value": "0x0",
        "input": "0x..."
      }
    }
  ]
}
```

The example is illustrative.

The exact JSON structure should follow existing Ethereum RPC conventions.

Include all transaction fields required to reconstruct the original signed inner transaction.

Preserve integer encoding conventions used by the existing RPC implementation.

Support:

- `eth_sendRawTransaction`
- `eth_getTransactionByHash`
- `eth_getTransactionReceipt`
- `eth_getBlockByHash`
- `eth_getBlockByNumber`
- `eth_getTransactionByBlockHashAndIndex`
- `eth_getTransactionByBlockNumberAndIndex`
- Block transaction count methods.
- Existing log filtering methods.
- Existing TxPool inspection methods, where applicable.

When requesting an inner transaction by its hash, return the standard not-found result unless it was independently included as a top-level transaction.

Do not expose inner transactions as independent mined transactions.

Do not assign independent block transaction indexes to inner transactions.

Do not introduce custom RPC methods unless required for the core implementation.

## 15. Chain configuration and activation

Introduce a chain configuration parameter for activating Bundle Transactions.

Suggested field:

```go
BundleTxBlock *big.Int
```

Follow existing hard-fork activation conventions.

Requirements:

- Bundle Transactions must be disabled by default.
- Bundle Transactions must be rejected before activation.
- Bundle Transactions must be accepted after activation.
- Existing networks must continue working without configuration changes.
- Implement required chain configuration compatibility checks.
- Ensure that activation rules are consistent across transaction admission, block production, and block verification.
- Apply consensus rules using the block being executed, not the current chain head.
- Preserve deterministic historical block replay.

Execution flags must remain unsupported after bundle activation.

Do not introduce a separate activation parameter for `AllowFailure` until that functionality is implemented.

Future execution flags must be activated using explicit consensus rules.

Do not require changes to Raft consensus itself unless the existing implementation contains transaction-type-specific assumptions.

## 16. Expected implementation areas

Inspect the following components and modify them as necessary:

```text
core/types/
    transaction.go
    transaction_signing.go
    transaction_marshalling.go
    receipt.go
    bundle_tx.go

core/
    bundle_processor.go
    state_processor.go
    state_transition.go
    state_prefetcher.go
    tx_pool.go

core/state/
    statedb.go

miner/
    worker.go

internal/ethapi/

params/
    config.go
```

This list is illustrative.

The actual repository may use different file names, interfaces, or processing architecture.

Inspect all relevant call sites rather than limiting the implementation to this list.

Avoid unnecessary modifications to:

```text
core/vm/
core/rawdb/
consensus/
raft/
```

Prefer an isolated bundle implementation over extensive changes to existing regular transaction processing.

## 17. Required tests

Add comprehensive unit and integration tests using existing repository test infrastructure.

### 17.1 Transaction encoding and signing

Test:

- Binary encoding and decoding.
- RLP round-trip.
- JSON round-trip.
- Stable transaction hash.
- Envelope sender recovery.
- Inner transaction sender recovery.
- Envelope signing.
- Deep copy correctness.
- Transaction immutability.
- Signature invalidation when an inner transaction changes.
- Signature invalidation when inner transaction order changes.
- Signature invalidation when execution flags change.
- Preservation of the original inner transaction hash.
- Preservation of the original inner transaction signature.
- Invalid signature rejection.
- Unsupported transaction type rejection.
- Nested bundle rejection.
- Empty bundle rejection.
- Oversized bundle rejection.
- Transaction count limit.

### 17.2 Execution flags

Test:

- Encoding and decoding zero flags.
- Preservation of flags during transaction copying.
- Preservation of flags during JSON serialization.
- Rejection of non-zero flags.
- Rejection of the reserved `AllowFailure` flag.
- Rejection of unknown flags.
- Rejection of multiple unsupported bits.
- Rejection of unsupported flags during TxPool admission.
- Rejection of unsupported flags during block verification.
- Rejection of unsupported flags in the last bundle item before any execution starts.
- Envelope signature invalidation when flags are modified.
- Preservation of inner transaction hash and signature when bundle flags change.

Verify that rejected flags do not consume nonces, modify StateDB, consume block gas, or generate receipts.

### 17.3 Successful execution

Test:

- Multiple successful inner transactions.
- Multiple senders.
- Multiple transactions from the same sender.
- Envelope sender also being an inner sender.
- Correct nonce progression.
- Correct balance transfers.
- Correct contract storage updates.
- Correct execution order.
- Dependencies on preceding inner transaction state changes.
- Contract creation.
- Correct contract creation address.
- Correct `msg.sender`.
- Correct `tx.origin`.
- Correct block execution context.
- Correct event ordering.
- One receipt per bundle.

### 17.4 Failed execution

Test failures in:

- The first inner transaction.
- A middle inner transaction.
- The last inner transaction.
- Contract REVERT.
- EVM out of gas.
- Invalid opcode.
- Insufficient balance for a value transfer.

Verify that:

- All execution-related state changes are reverted.
- All envelope and inner transaction nonces are consumed.
- Nonces of unexecuted inner transactions are consumed.
- Contract creations are reverted.
- Contract storage changes are reverted.
- Balance transfers are reverted.
- Bundle logs are discarded.
- Gas already consumed is preserved.
- Unexecuted transactions consume no execution gas.
- The bundle receipt status is failed.
- The block remains valid.

### 17.5 Invalid bundle

Test:

- Invalid envelope signature.
- Invalid signature in the last inner transaction.
- Invalid nonce in the last inner transaction.
- Nonce gaps.
- Duplicate nonces.
- Nonce overflow.
- Invalid chain ID.
- Nested bundle.
- Unsupported private transaction.
- Unsupported execution flags.
- Invalid intrinsic gas.
- Insufficient envelope gas limit.

Verify that:

- No execution starts.
- No nonce is consumed.
- StateDB remains unchanged.
- Block gas accounting remains unchanged.
- No receipt is created.

### 17.6 State isolation

Test:

- A successful regular transaction followed by a failed bundle.
- A failed bundle followed by a successful regular transaction.
- A successful bundle followed by a regular transaction.
- Multiple successful bundles in one block.
- Multiple failed bundles in one block.
- Successful and failed bundles mixed in one block.
- Existing state changes before a bundle are preserved.
- Existing logs before a bundle are preserved.
- Subsequent transactions observe the correct accepted state.
- Failed bundles do not leave stale snapshots.
- Failed bundles do not corrupt trie state.
- State commit and reload produce the expected result.
- Relevant supported hard-fork-specific state transitions.

### 17.7 TxPool

Test:

- Bundle submission.
- Bundle pending and queued behavior.
- Invalid bundle rejection.
- Envelope nonce conflicts.
- Inner nonce conflicts.
- Independent execution of an inner transaction before the bundle.
- Independent execution attempt after a successful bundle.
- Independent execution attempt after a failed bundle.
- Stale bundle removal.
- TxPool reset after block insertion.
- Transaction replacement behavior.
- Temporarily unavailable bundle handling.
- Permanently invalid bundle handling.

### 17.8 Gas accounting

Test:

- Successful bundle gas consumption.
- Failed bundle gas consumption.
- Block gas limit enforcement.
- Envelope gas limit enforcement.
- Inner gas limit enforcement.
- Gas sum overflow rejection.
- Correct cumulative gas usage.
- No monetary gas charges.
- No coinbase rewards from bundle gas.
- No fee burning from bundle gas.
- No double-counting of gas.
- Restoration of unused reserved gas.
- Unchanged standalone transaction gas semantics.

### 17.9 Storage and RPC

Test:

- Envelope lookup by transaction hash.
- Envelope receipt lookup.
- Inner transaction lookup returns not found.
- Independently mined inner transaction remains discoverable.
- Block transaction count.
- One transaction trie entry per envelope.
- One receipt trie entry per envelope.
- Correct bundle RPC representation.
- Correct execution flags RPC representation.
- Correct logs bloom.
- Correct log transaction hash and index.
- Correct block-wide log indexes.
- Block database persistence and reload.
- Existing log filtering behavior.

### 17.10 Consensus consistency

Test:

- Produce a block containing bundle transactions.
- Import the block through the standard block processing path.
- Verify identical StateRoot, TransactionsRoot, ReceiptsRoot, and GasUsed.
- Verify identical state after block replay.
- Verify invalid bundle rejection during block import.
- Verify successful processing of failed bundles.
- Verify activation before and after the configured fork block.
- Verify that historical block replay uses the correct activation rules.
- Verify that regular transaction execution remains unchanged.

## 18. Performance requirements

Prefer correctness over premature optimization.

However:

- Avoid unnecessary signature recovery.
- Avoid unnecessary transaction decoding.
- Avoid duplicate execution.
- Avoid redundant StateDB copies.
- Avoid persistent storage duplication.
- Avoid scanning the entire TxPool unnecessarily.
- Avoid introducing additional transaction indexes.
- Avoid unnecessary changes to regular transaction processing.

Add benchmarks where practical, covering:

- Bundles containing 2 transactions.
- Bundles containing 8 transactions.
- Bundles containing 16 transactions.
- Bundles containing 32 transactions.
- Successful bundles.
- Bundles failing at the first transaction.
- Bundles failing at the last transaction.
- StateDB isolation overhead.
- Comparison against equivalent standalone transactions.

Do not implement a custom multi-transaction journal unless StateDB copying proves unsuitable for correctness or integration.

Document any significant performance limitations discovered during implementation.

## 19. Documentation and deliverables

Deliver a complete implementation, not pseudocode.

The implementation must include:

1. Bundle transaction type.
2. Bundle transaction item structure.
3. Reserved execution flags.
4. Encoding and decoding.
5. Signing and sender recovery.
6. Bundle validation.
7. Atomic execution.
8. Nonce consumption.
9. Gas accounting.
10. Receipt handling.
11. TxPool integration.
12. Block production integration.
13. Block verification integration.
14. RPC support.
15. Chain configuration and activation.
16. Unit and integration tests.
17. Documentation.

Add a dedicated documentation file, for example:

```text
docs/bundle-transactions.md
```

Document:

- Transaction format.
- Canonical encoding format.
- Signing format.
- Activation procedure.
- Validation rules.
- Execution algorithm.
- Nonce semantics.
- Execution flags.
- Future flag activation requirements.
- Gas accounting.
- Receipt semantics.
- Error classification.
- TxPool behavior.
- Transaction indexing behavior.
- Supported and unsupported inner transaction types.
- Known limitations.
- StateDB isolation strategy.
- How to construct, sign, encode, and submit a bundle using Go.

Include a working Go example demonstrating:

1. Construction of two regular Ethereum transactions.
2. Signing them with different private keys.
3. Wrapping them into `BundleTxItem` structures with zero flags.
4. Construction of a Bundle Transaction.
5. Signing the envelope.
6. Binary serialization.
7. Submission through `eth_sendRawTransaction`.
8. Receipt retrieval.

Run relevant existing tests and all newly added tests.

Fix implementation-related compilation errors and regressions.

Do not claim that tests pass unless they were actually executed successfully.

If some tests cannot be executed due to environmental restrictions, report the exact restrictions and commands that remain to be executed.

Provide a final implementation summary containing:

- Modified files.
- Architectural decisions.
- Transaction encoding decisions.
- Consensus changes.
- StateDB isolation strategy.
- Test commands and results.
- Benchmark results, if executed.
- Known limitations.
- Remaining risks.
- Any deviations from these requirements and their justification.

## 20. Acceptance criteria

### Scenario A: Successful bundle

Initial state:

```text
A.nonce = 10
B.nonce = 20
C.nonce = 30
D.nonce = 40
```

Bundle:

```text
Envelope:
    Sender A
    Nonce 10

Inner transactions:

    Tx1:
        Sender B
        Nonce 20
        Flags 0

    Tx2:
        Sender C
        Nonce 30
        Flags 0

    Tx3:
        Sender B
        Nonce 21
        Flags 0

    Tx4:
        Sender D
        Nonce 40
        Flags 0
```

Expected result:

```text
A.nonce = 11
B.nonce = 22
C.nonce = 31
D.nonce = 41

All state changes committed.
All generated logs preserved.

Bundle receipt status = successful.
```

### Scenario B: Execution failure in Tx2

Expected result:

```text
A.nonce = 11
B.nonce = 22
C.nonce = 31
D.nonce = 41

Tx1 execution changes reverted.
Tx2 execution changes reverted.
Tx3 not executed.
Tx4 not executed.

No execution-related state changes committed.
No bundle logs preserved.

Bundle receipt status = failed.
```

All nonces are consumed even though Tx3 and Tx4 were never executed.

### Scenario C: Invalid signature or invalid nonce in Tx4

Expected result:

```text
A.nonce = 10
B.nonce = 20
C.nonce = 30
D.nonce = 40

No execution started.
Bundle rejected.
No receipt created.
No block gas consumed.
```

### Scenario D: Unsupported execution flags in Tx4

```text
Tx4.Flags = 0x1
```

Expected result:

```text
A.nonce = 10
B.nonce = 20
C.nonce = 30
D.nonce = 40

No execution started.
Bundle rejected.
No receipt created.
No block gas consumed.
```

The reserved `AllowFailure` flag is not supported in the initial implementation.

### Scenario E: Nested bundle

```text
Bundle:
    Inner Tx1: RegularTx
    Inner Tx2: BundleTx
```

Expected result:

```text
Bundle rejected.
No execution started.
No nonces consumed.
No receipt created.
```

### Scenario F: Independent inner transaction execution

An inner transaction may be independently submitted as a regular transaction.

If it is included in a block before the bundle, the bundle must become invalid when its nonce requirements are no longer satisfied.

If the bundle is included first, the corresponding standalone transaction must become invalid due to its consumed nonce.

This applies regardless of whether bundle execution succeeds or fails.

### Scenario G: Indexing

For every included bundle:

```text
Envelope transaction lookup: available
Envelope receipt lookup:     available
Inner transaction lookup:    not available
Inner receipt lookup:        not available
```

An independently mined inner transaction may be discoverable through its normal top-level transaction lookup entry.

### Scenario H: Consensus consistency

A block containing regular transactions, successful bundles, and failed bundles must produce identical consensus results during block production and independent block verification.

## 21. Final consensus invariants

The following invariants must always hold:

1. A valid bundle included in a block consumes the nonce of the envelope and every inner transaction.
2. Execution-related state changes are committed only when all inner transactions execute successfully.
3. A failed bundle consumes all required nonces but commits no execution-related state changes.
4. An invalid bundle consumes no nonces and changes no state.
5. Only the envelope is indexed as a top-level transaction.
6. Only one consensus receipt is generated per bundle.
7. Inner transactions remain ordinary independently executable signed Ethereum transactions.
8. Nested bundles are prohibited.
9. All execution flags must be zero until explicitly supported by future consensus rules.
10. Monetary gas payment is not required, but gas accounting remains enforced.
11. Block production and block verification must use identical bundle execution semantics.
12. Existing regular Ethereum transaction behavior must remain unchanged.

These invariants take precedence over implementation convenience.