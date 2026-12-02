package ethapi

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/consensus/ethash"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/rawdb"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethdb"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
)

type bundleRPCBackend struct {
	StubBackend
	db    ethdb.Database
	chain *core.BlockChain
	pool  *core.TxPool
}

func (b *bundleRPCBackend) CurrentBlock() *types.Block       { return b.chain.CurrentBlock() }
func (b *bundleRPCBackend) ChainConfig() *params.ChainConfig { return b.chain.Config() }
func (b *bundleRPCBackend) SendTx(_ context.Context, tx *types.Transaction) error {
	return b.pool.AddLocal(tx)
}

func (b *bundleRPCBackend) GetPoolTransaction(hash common.Hash) *types.Transaction {
	return b.pool.Get(hash)
}
func (b *bundleRPCBackend) GetTransaction(_ context.Context, hash common.Hash) (*types.Transaction, common.Hash, uint64, uint64, error) {
	tx, block, number, index := rawdb.ReadTransaction(b.db, hash)
	return tx, block, number, index, nil
}

func (b *bundleRPCBackend) GetReceipts(_ context.Context, hash common.Hash) (types.Receipts, error) {
	return b.chain.GetReceiptsByHash(hash), nil
}

func (b *bundleRPCBackend) BlockByNumber(_ context.Context, n rpc.BlockNumber) (*types.Block, error) {
	return b.chain.GetBlockByNumber(uint64(n)), nil
}

func (b *bundleRPCBackend) BlockByHash(_ context.Context, hash common.Hash) (*types.Block, error) {
	return b.chain.GetBlockByHash(hash), nil
}

func (b *bundleRPCBackend) GetTd(_ context.Context, hash common.Hash) *big.Int {
	return b.chain.GetTdByHash(hash)
}

func (b *bundleRPCBackend) TxPoolContent() (map[common.Address]types.Transactions, map[common.Address]types.Transactions) {
	return b.pool.Content()
}

func TestBundleRPC(t *testing.T) {
	config := *params.AllEthashProtocolChanges
	config.IsQuorum = true
	config.EnableGasPriceBlock = nil
	config.BundleTxBlock = big.NewInt(2)
	config.BerlinBlock = big.NewInt(0)
	signer := types.LatestSigner(&config)
	keyA, err := crypto.GenerateKey()
	require.NoError(t, err)
	keyB, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(keyA.PublicKey)
	innerSender := crypto.PubkeyToAddress(keyB.PublicKey)
	recipient := common.Address{19: 0xbb}

	txBefore := types.MustSignNewTx(keyA, signer, &types.LegacyTx{To: &recipient, Gas: params.TxGas})
	txAfter := types.MustSignNewTx(keyA, signer, &types.LegacyTx{Nonce: 2, To: &recipient, Gas: params.TxGas})
	inner := types.MustSignNewTx(keyB, signer, &types.LegacyTx{To: &recipient, Gas: params.TxGas})
	bundle := types.MustSignNewTx(keyA, signer, &types.BundleTx{
		ChainID: config.ChainID, Nonce: 1, Gas: params.TxGas, Transactions: []types.BundleTxItem{{Tx: inner}},
	})
	raw, err := bundle.MarshalBinary()
	require.NoError(t, err)

	genesis := &core.Genesis{Config: &config, GasLimit: 500000, Difficulty: big.NewInt(1)}
	writer := rawdb.NewMemoryDatabase()
	genesisBlock := genesis.MustCommit(writer)
	engine := ethash.NewFaker()
	blocks, _ := core.GenerateChain(&config, genesisBlock, engine, writer, 2, func(i int, block *core.BlockGen) {
		if i == 1 {
			block.AddTx(txBefore)
			block.AddTx(bundle)
			block.AddTx(txAfter)
		}
	})
	db := rawdb.NewMemoryDatabase()
	genesis.MustCommit(db)
	chain, err := core.NewBlockChain(db, nil, &config, engine, vm.Config{}, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()

	poolConfig := core.DefaultTxPoolConfig
	poolConfig.Journal = ""
	pool := core.NewTxPool(poolConfig, &config, chain)
	defer pool.Stop()
	backend := &bundleRPCBackend{db: db, chain: chain, pool: pool}
	server := rpc.NewServer()
	require.NoError(t, server.RegisterName("eth", NewPublicTransactionPoolAPI(backend, new(AddrLocker))))
	require.NoError(t, server.RegisterName("eth", NewPublicBlockChainAPI(backend)))
	require.NoError(t, server.RegisterName("txpool", NewPublicTxPoolAPI(backend)))
	defer server.Stop()
	client := rpc.DialInProc(server)
	defer client.Close()

	var hash common.Hash
	require.Error(t, client.Call(&hash, "eth_sendRawTransaction", hexutil.Bytes(raw)))
	_, err = chain.InsertChain(types.Blocks{blocks[0]})
	require.NoError(t, err)
	// Wait for the pool to process the head event at the activation boundary.
	require.Eventually(t, func() bool {
		return client.Call(&hash, "eth_sendRawTransaction", hexutil.Bytes(raw)) == nil
	}, 2*time.Second, 10*time.Millisecond)
	require.Equal(t, bundle.Hash(), hash)

	var result *RPCTransaction
	require.NoError(t, client.Call(&result, "eth_getTransactionByHash", hash))
	require.Equal(t, sender, result.From)
	require.Nil(t, result.To)
	require.Nil(t, result.BlockHash)
	require.Len(t, result.Transactions, 1)
	require.Zero(t, result.Transactions[0].Flags)
	require.Equal(t, innerSender, result.Transactions[0].Tx.From)
	require.Equal(t, inner.Hash(), result.Transactions[0].Tx.Hash)
	require.Nil(t, result.Transactions[0].Tx.TransactionIndex)
	var decoded *types.Transaction
	require.NoError(t, client.Call(&decoded, "eth_getTransactionByHash", hash))
	require.Equal(t, hash, decoded.Hash())
	require.Zero(t, decoded.BundleTransactions()[0].Flags)
	var content map[string]map[string]map[string]*RPCTransaction
	require.NoError(t, client.Call(&content, "txpool_content"))
	require.Equal(t, hash, content["queued"][sender.Hex()]["1"].Hash)

	_, err = chain.InsertChain(types.Blocks{blocks[1]})
	require.NoError(t, err)
	block := blocks[1]
	var count hexutil.Uint64
	require.NoError(t, client.Call(&count, "eth_getBlockTransactionCountByHash", block.Hash()))
	require.EqualValues(t, 3, count)
	require.NoError(t, client.Call(&count, "eth_getBlockTransactionCountByNumber", "0x2"))
	require.EqualValues(t, 3, count)
	require.NoError(t, client.Call(&result, "eth_getTransactionByHash", hash))
	require.Equal(t, block.Hash(), *result.BlockHash)
	require.EqualValues(t, 1, *result.TransactionIndex)
	for method, argument := range map[string]interface{}{
		"eth_getTransactionByBlockHashAndIndex":   block.Hash(),
		"eth_getTransactionByBlockNumberAndIndex": "0x2",
	} {
		var indexed *RPCTransaction
		require.NoError(t, client.Call(&indexed, method, argument, "0x1"))
		require.Equal(t, result, indexed)
	}
	for method, argument := range map[string]interface{}{
		"eth_getBlockByHash":   block.Hash(),
		"eth_getBlockByNumber": "0x2",
	} {
		var full struct{ Transactions []*RPCTransaction }
		require.NoError(t, client.Call(&full, method, argument, true))
		require.Len(t, full.Transactions, 3)
		require.Equal(t, result, full.Transactions[1])
	}
	var receipt *types.Receipt
	require.NoError(t, client.Call(&receipt, "eth_getTransactionReceipt", hash))
	require.NotNil(t, receipt)
	require.EqualValues(t, types.BundleTxType, receipt.Type)
	require.EqualValues(t, types.ReceiptStatusSuccessful, receipt.Status)
	require.Equal(t, hash, receipt.TxHash)
	require.Zero(t, receipt.ContractAddress)
	require.EqualValues(t, params.TxGas, receipt.GasUsed)
	require.EqualValues(t, 2*params.TxGas, receipt.CumulativeGasUsed)
	var unknown *RPCTransaction
	require.NoError(t, client.Call(&unknown, "eth_getTransactionByHash", inner.Hash()))
	require.Nil(t, unknown)
	var unknownReceipt *types.Receipt
	require.NoError(t, client.Call(&unknownReceipt, "eth_getTransactionReceipt", inner.Hash()))
	require.Nil(t, unknownReceipt)
}
