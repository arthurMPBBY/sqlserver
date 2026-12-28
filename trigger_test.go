package sqlserver_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ormy-go/ormy"
	"github.com/ormy-go/ormy/clause"
	"github.com/ormy-go/sqlserver"
)

type triggerItem struct {
	ID        int64     `gorm:"primaryKey"`
	Name      string    `gorm:"size:100;uniqueIndex"`
	CreatedOn time.Time `gorm:"default:GETDATE();->"`
}

func setupTriggerTable(t *testing.T) *ormy.DB {
	t.Helper()

	return setupItemsTable(t, true, &ormy.Config{TranslateError: true})
}

func setupItemsTable(t *testing.T, withTrigger bool, config *ormy.Config) *ormy.DB {
	t.Helper()

	db, err := ormy.Open(sqlserver.Open(sqlserverDSN), config)
	if err != nil {
		t.Fatal(err)
	}

	queries := make([]string, 0, 4)
	queries = append(queries,
		"DROP TABLE IF EXISTS trigger_items",
		`CREATE TABLE trigger_items (
			id BIGINT IDENTITY(1,1) PRIMARY KEY,
			name NVARCHAR(100) UNIQUE,
			created_on DATETIME2 DEFAULT GETDATE()
		)`,
	)
	if withTrigger {
		queries = append(queries, "CREATE TRIGGER trigger_items_noop ON trigger_items AFTER INSERT, UPDATE AS BEGIN SET NOCOUNT ON; END")
	}

	for _, query := range queries {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}

	t.Cleanup(func() {
		if err := db.Exec("DROP TABLE IF EXISTS trigger_items").Error; err != nil {
			t.Error(err)
		}
	})

	return db
}

func assertTriggerItems(t *testing.T, db *ormy.DB, items ...triggerItem) {
	t.Helper()

	for _, item := range items {
		if item.ID == 0 || item.CreatedOn.IsZero() {
			t.Fatalf("expected the default values to be returned, got %+v", item)
		}

		var got triggerItem
		if err := db.First(&got, item.ID).Error; err != nil {
			t.Fatal(err)
		}

		if got.Name != item.Name {
			t.Fatalf("expected %q with ID %d, got %q", item.Name, item.ID, got.Name)
		}
	}
}

func TestCreateOnTableWithTrigger(t *testing.T) {
	db := setupTriggerTable(t)

	item := triggerItem{Name: "one"}
	result := db.Create(&item)
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	if result.RowsAffected != 1 {
		t.Fatalf("expected 1 row affected, got %d", result.RowsAffected)
	}

	items := make([]triggerItem, 0, 4)
	items = append(items, triggerItem{Name: "two"}, triggerItem{Name: "three"})
	if err := db.Create(&items).Error; err != nil {
		t.Fatal(err)
	}

	explicit := triggerItem{ID: 100, Name: "hundred"}
	if err := db.Create(&explicit).Error; err != nil {
		t.Fatal(err)
	}

	assertTriggerItems(t, db, append(items, item, explicit)...)

	// An error from the second attempt is still reported.
	if err := db.Create(&triggerItem{Name: "one"}).Error; !errors.Is(err, ormy.ErrDuplicatedKey) {
		t.Fatalf("expected a duplicated key error, got %v", err)
	}
}

func TestUpsertOnTableWithTrigger(t *testing.T) {
	db := setupTriggerTable(t)

	item := triggerItem{Name: "one"}
	if err := db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}

	item.Name = "updated"
	if err := db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&item).Error; err != nil {
		t.Fatal(err)
	}

	assertTriggerItems(t, db, item)
}

// shuffledItems returns new items whose names are not in insertion order.
func shuffledItems(prefix string, n int) []triggerItem {
	items := make([]triggerItem, n)
	for i := range items {
		items[i].Name = fmt.Sprintf("%s-%04d", prefix, (i*7919)%n)
	}
	return items
}

// assertEveryID compares each item's ID with the name stored under it.
func assertEveryID(t *testing.T, db *ormy.DB, items []triggerItem) {
	t.Helper()

	var stored []triggerItem
	if err := db.Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(items) {
		t.Fatalf("expected %d rows, got %d", len(items), len(stored))
	}

	names := make(map[int64]string, len(stored))
	for _, item := range stored {
		names[item.ID] = item.Name
	}

	wrong := 0
	for _, item := range items {
		if names[item.ID] != item.Name {
			wrong++
		}
	}
	if wrong > 0 {
		t.Fatalf("%d of %d items got the ID of another row", wrong, len(items))
	}
}

func TestCreateSliceIDs(t *testing.T) {
	for name, withTrigger := range map[string]bool{"trigger": true, "no trigger": false} {
		for _, size := range []int{5, 500, 1000} {
			t.Run(fmt.Sprintf("%s/insert %d", name, size), func(t *testing.T) {
				db := setupItemsTable(t, withTrigger, &ormy.Config{})

				items := shuffledItems("new", size)
				if err := db.Create(&items).Error; err != nil {
					t.Fatal(err)
				}

				assertEveryID(t, db, items)
			})

			t.Run(fmt.Sprintf("%s/upsert %d", name, size), func(t *testing.T) {
				db := setupItemsTable(t, withTrigger, &ormy.Config{})

				existing := shuffledItems("old", size/2+1)
				if err := db.Create(&existing).Error; err != nil {
					t.Fatal(err)
				}

				// Alternate new and existing records, with the existing ones reversed.
				items := make([]triggerItem, 0, len(existing)*2)
				for i, item := range shuffledItems("new", size/2+1) {
					old := existing[len(existing)-1-i]
					old.Name += "-updated"
					items = append(items, item, old)
				}

				if err := db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&items).Error; err != nil {
					t.Fatal(err)
				}

				assertEveryID(t, db, items)
			})
		}
	}
}

func TestCreateOnTableWithTriggerPrepared(t *testing.T) {
	db := setupItemsTable(t, true, &ormy.Config{PrepareStmt: true})

	items := []triggerItem{{Name: "one"}, {Name: "two"}, {Name: "three"}}
	for i := range items {
		if err := db.Create(&items[i]).Error; err != nil {
			t.Fatal(err)
		}
	}

	assertTriggerItems(t, db, items...)
}

func TestCreateOnTableWithTriggerInTransaction(t *testing.T) {
	for _, prepare := range []bool{false, true} {
		db := setupItemsTable(t, true, &ormy.Config{PrepareStmt: prepare})

		items := []triggerItem{{Name: "one"}, {Name: "two"}}
		if err := db.Transaction(func(tx *ormy.DB) error {
			for i := range items {
				if err := tx.Create(&items[i]).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		assertTriggerItems(t, db, items...)

		rollback := errors.New("rollback")
		if err := db.Transaction(func(tx *ormy.DB) error {
			if err := tx.Create(&triggerItem{Name: "three"}).Error; err != nil {
				return err
			}
			return rollback
		}); !errors.Is(err, rollback) {
			t.Fatalf("expected the rollback error, got %v", err)
		}

		assertEveryID(t, db, items)
	}
}
