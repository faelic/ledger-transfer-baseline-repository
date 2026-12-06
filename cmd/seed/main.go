package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	db "ledger-service/db/sqlc"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig(os.Getenv("DB_TEST_SOURCE"))
	if err != nil || !strings.HasSuffix(configDatabase(config), "_test") {
		log.Fatal("DB_TEST_SOURCE must identify a dedicated *_test database")
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	if err := seed(ctx, pool); err != nil {
		log.Fatal(err)
	}
}

func configDatabase(config *pgxpool.Config) string {
	if config == nil {
		return ""
	}
	return config.ConnConfig.Database
}

func seed(ctx context.Context, pool *pgxpool.Pool) error {
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM accounts").Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return fmt.Errorf("seed requires an empty accounts table; use a fresh database")
	}
	store := db.NewStore(pool)
	fmt.Println("owner,public_id,account_number,currency,balance_minor_units")
	for i, name := range []string{"sender", "recipient_one", "recipient_two"} {
		account, err := store.CreateAccountTx(ctx, db.CreateAccountTxParams{Owner: name, Currency: "USD"})
		if err != nil {
			return err
		}
		if i == 0 {
			funded, err := store.DepositTx(ctx, db.DepositTxParams{
				AccountPublicID: account.PublicID, Amount: 10_000,
				Narration: "Synthetic opening balance", Actor: "seed",
			})
			if err != nil {
				return err
			}
			account = funded.Account
		}
		fmt.Printf("%s,%s,%s,%s,%d\n", name, account.PublicID, account.AccountNumber, account.Currency, account.Balance)
	}
	return nil
}
