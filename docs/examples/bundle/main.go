package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/params"
	"github.com/ethereum/go-ethereum/rpc"
)

func main() {
	endpoint := flag.String("rpc", "http://127.0.0.1:8545", "адрес RPC-узла")
	address := flag.String("to", "", "адрес получателя без кода")
	flag.Parse()
	if !common.IsHexAddress(*address) {
		log.Fatal("укажите Ethereum-адрес получателя через -to")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := submit(ctx, *endpoint, common.HexToAddress(*address)); err != nil {
		log.Fatal(err)
	}
}

func submit(ctx context.Context, endpoint string, to common.Address) error {
	keyA, err := crypto.HexToECDSA(strings.TrimPrefix(os.Getenv("BUNDLE_KEY_A"), "0x"))
	if err != nil {
		return fmt.Errorf("не удалось прочитать BUNDLE_KEY_A: %w", err)
	}
	keyB, err := crypto.HexToECDSA(strings.TrimPrefix(os.Getenv("BUNDLE_KEY_B"), "0x"))
	if err != nil {
		return fmt.Errorf("не удалось прочитать BUNDLE_KEY_B: %w", err)
	}
	a, b := crypto.PubkeyToAddress(keyA.PublicKey), crypto.PubkeyToAddress(keyB.PublicKey)
	if a == b {
		return errors.New("BUNDLE_KEY_A и BUNDLE_KEY_B должны принадлежать разным аккаунтам")
	}

	client, err := rpc.DialContext(ctx, endpoint)
	if err != nil {
		return err
	}
	defer client.Close()
	eth := ethclient.NewClient(client)
	chainID, err := eth.ChainID(ctx)
	if err != nil {
		return err
	}
	aNonce, err := eth.PendingNonceAt(ctx, a)
	if err != nil {
		return err
	}
	bNonce, err := eth.PendingNonceAt(ctx, b)
	if err != nil {
		return err
	}

	legacy := types.NewEIP155Signer(chainID)
	first, err := types.SignNewTx(keyA, legacy, &types.LegacyTx{To: &to, Nonce: aNonce + 1, Gas: params.TxGas})
	if err != nil {
		return err
	}
	second, err := types.SignNewTx(keyB, legacy, &types.LegacyTx{To: &to, Nonce: bNonce, Gas: params.TxGas})
	if err != nil {
		return err
	}
	bundle, err := types.SignNewTx(keyA, types.LatestSignerForChainID(chainID), &types.BundleTx{
		ChainID: chainID, Nonce: aNonce, Gas: first.Gas() + second.Gas(),
		Transactions: []types.BundleTxItem{{Tx: first}, {Tx: second}},
	})
	if err != nil {
		return err
	}
	raw, err := bundle.MarshalBinary()
	if err != nil {
		return err
	}
	var hash common.Hash
	if err := client.CallContext(ctx, &hash, "eth_sendRawTransaction", hexutil.Bytes(raw)); err != nil {
		return err
	}
	fmt.Printf("Пакет %s отправлен\n", hash.Hex())

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		receipt, err := eth.TransactionReceipt(ctx, hash)
		if err == nil {
			fmt.Printf("Блок %s, статус %d, использовано газа %d\n", receipt.BlockNumber, receipt.Status, receipt.GasUsed)
			return nil
		}
		if !errors.Is(err, ethereum.NotFound) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
