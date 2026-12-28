package ebookmail

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Silo-Server/silo-server/internal/idgen"
)

// Owner is the profile whose addresses and deliveries a call reads or writes.
type Owner struct {
	UserID    int
	ProfileID string
}

// Store keeps the addresses and deliveries of every profile.
type Store struct{ pool *pgxpool.Pool }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

const destinationColumns = `id, name, address, is_default, created_at`

func scanDestination(row pgx.Row) (Destination, error) {
	var d Destination
	err := row.Scan(&d.ID, &d.Name, &d.Address, &d.IsDefault, &d.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrDestinationNotFound
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.ConstraintName == "ebook_email_destinations_address_uniq" {
		return d, ErrDuplicateAddress
	}
	return d, err
}

// Destinations lists a profile's addresses, oldest first.
func (s *Store) Destinations(ctx context.Context, owner Owner) ([]Destination, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+destinationColumns+` FROM ebook_email_destinations
		WHERE user_id = $1 AND profile_id = $2 ORDER BY created_at, id`, owner.UserID, owner.ProfileID)
	if err != nil {
		return nil, fmt.Errorf("list ebook email destinations: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Destination, error) { return scanDestination(row) })
	if err != nil {
		return nil, fmt.Errorf("list ebook email destinations: %w", err)
	}
	return list, nil
}

// Destination reads one address.
func (s *Store) Destination(ctx context.Context, owner Owner, id string) (Destination, error) {
	if !validID(id) {
		return Destination{}, ErrDestinationNotFound
	}
	return scanDestination(s.pool.QueryRow(ctx, `SELECT `+destinationColumns+` FROM ebook_email_destinations
		WHERE user_id = $1 AND profile_id = $2 AND id = $3`, owner.UserID, owner.ProfileID, id))
}

// changeDestinations runs one change to a profile's addresses at a time, so
// the limit and the single default hold.
func (s *Store) changeDestinations(ctx context.Context, owner Owner, change func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::integer, hashtext('ebook-email:' || $2))`, owner.UserID, owner.ProfileID); err != nil {
			return fmt.Errorf("lock ebook email destinations: %w", err)
		}
		return change(tx)
	})
}

func clearDefault(ctx context.Context, tx pgx.Tx, owner Owner) error {
	_, err := tx.Exec(ctx, `UPDATE ebook_email_destinations SET is_default = false, updated_at = now()
		WHERE user_id = $1 AND profile_id = $2 AND is_default`, owner.UserID, owner.ProfileID)
	return err
}

// CreateDestination saves an address. A profile's first is its default.
func (s *Store) CreateDestination(ctx context.Context, owner Owner, name, address string, isDefault bool) (Destination, error) {
	var created Destination
	id, err := idgen.NextID()
	if err != nil {
		return created, fmt.Errorf("ebook email destination id: %w", err)
	}
	err = s.changeDestinations(ctx, owner, func(tx pgx.Tx) error {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM ebook_email_destinations WHERE user_id = $1 AND profile_id = $2`,
			owner.UserID, owner.ProfileID).Scan(&count); err != nil {
			return err
		}
		if count >= MaxDestinations {
			return ErrDestinationLimit
		}
		if isDefault {
			if err := clearDefault(ctx, tx, owner); err != nil {
				return err
			}
		}
		created, err = scanDestination(tx.QueryRow(ctx, `INSERT INTO ebook_email_destinations (id, user_id, profile_id, name, address, is_default)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+destinationColumns, id, owner.UserID, owner.ProfileID, name, address, isDefault || count == 0))
		return err
	})
	if err != nil {
		return Destination{}, fmt.Errorf("create ebook email destination: %w", err)
	}
	return created, nil
}

// UpdateDestination applies a patch whose values are already normalized.
func (s *Store) UpdateDestination(ctx context.Context, owner Owner, id string, patch DestinationPatch) (Destination, error) {
	if !validID(id) {
		return Destination{}, ErrDestinationNotFound
	}
	var updated Destination
	err := s.changeDestinations(ctx, owner, func(tx pgx.Tx) error {
		current, err := scanDestination(tx.QueryRow(ctx, `SELECT `+destinationColumns+` FROM ebook_email_destinations
			WHERE user_id = $1 AND profile_id = $2 AND id = $3`, owner.UserID, owner.ProfileID, id))
		if err != nil {
			return err
		}
		isDefault := current.IsDefault
		if patch.IsDefault != nil && *patch.IsDefault != isDefault {
			if isDefault {
				return ErrDefaultRequired
			}
			if err := clearDefault(ctx, tx, owner); err != nil {
				return err
			}
			isDefault = true
		}
		updated, err = scanDestination(tx.QueryRow(ctx, `UPDATE ebook_email_destinations
			SET name = COALESCE($4, name), address = COALESCE($5, address), is_default = $6, updated_at = now()
			WHERE user_id = $1 AND profile_id = $2 AND id = $3 RETURNING `+destinationColumns,
			owner.UserID, owner.ProfileID, id, patch.Name, patch.Address, isDefault))
		return err
	})
	if err != nil {
		return Destination{}, fmt.Errorf("update ebook email destination: %w", err)
	}
	return updated, nil
}

// DeleteDestination removes an address. When it was the default, the oldest
// one left takes over.
func (s *Store) DeleteDestination(ctx context.Context, owner Owner, id string) error {
	if !validID(id) {
		return ErrDestinationNotFound
	}
	err := s.changeDestinations(ctx, owner, func(tx pgx.Tx) error {
		var wasDefault bool
		err := tx.QueryRow(ctx, `DELETE FROM ebook_email_destinations WHERE user_id = $1 AND profile_id = $2 AND id = $3 RETURNING is_default`,
			owner.UserID, owner.ProfileID, id).Scan(&wasDefault)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDestinationNotFound
		}
		if err != nil || !wasDefault {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE ebook_email_destinations SET is_default = true, updated_at = now() WHERE id = (
			SELECT id FROM ebook_email_destinations WHERE user_id = $1 AND profile_id = $2 ORDER BY created_at, id LIMIT 1)`,
			owner.UserID, owner.ProfileID)
		return err
	})
	if err != nil {
		return fmt.Errorf("delete ebook email destination: %w", err)
	}
	return nil
}

// abandoned matches a delivery whose server is gone. The database's clock
// decides, so servers whose clocks differ agree.
var abandoned = fmt.Sprintf(`state = 'running' AND created_at < now() - interval '%d seconds'`, int(staleAfter.Seconds()))

var deliveryColumns = `id::text, content_id, file_id, destination_id, destination_name, state, failure, created_at, finished_at, ` + abandoned

func scanDelivery(row pgx.Row) (Delivery, error) {
	var d Delivery
	var isAbandoned bool
	err := row.Scan(&d.ID, &d.ContentID, &d.FileID, &d.DestinationID, &d.DestinationName, &d.State, &d.Failure, &d.CreatedAt, &d.FinishedAt, &isAbandoned)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrDeliveryNotFound
	}
	if err != nil {
		return d, fmt.Errorf("read ebook email delivery: %w", err)
	}
	if isAbandoned {
		d.State, d.Failure = StateFailed, FailureInterrupted
		d.FinishedAt = new(d.CreatedAt.Add(staleAfter))
	}
	return d, nil
}

var selectDelivery = `SELECT ` + deliveryColumns + ` FROM ebook_email_deliveries WHERE user_id = $1 AND profile_id = $2 AND id = $3::uuid`

// Delivery reads one delivery.
func (s *Store) Delivery(ctx context.Context, owner Owner, id string) (Delivery, error) {
	return scanDelivery(s.pool.QueryRow(ctx, selectDelivery, owner.UserID, owner.ProfileID, id))
}

// BeginDelivery records a delivery before anything is sent. It returns false
// with the stored delivery when the id is already recorded, so a repeated
// request sends nothing. perHour is how many the account may begin in an hour,
// whichever of its profiles asks.
func (s *Store) BeginDelivery(ctx context.Context, owner Owner, d Delivery, perHour int) (Delivery, bool, error) {
	var begun bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::integer, hashtext('ebook-email-send'))`, owner.UserID); err != nil {
			return fmt.Errorf("lock ebook email deliveries: %w", err)
		}
		stored, err := scanDelivery(tx.QueryRow(ctx, selectDelivery, owner.UserID, owner.ProfileID, d.ID))
		if err == nil {
			d = stored
			return nil
		}
		if !errors.Is(err, ErrDeliveryNotFound) {
			return err
		}
		// The limit is reached while the perHour-th newest is under an hour old.
		var wait float64
		err = tx.QueryRow(ctx, `SELECT extract(epoch FROM created_at + interval '1 hour' - now())::float8 FROM ebook_email_deliveries
			WHERE user_id = $1 AND created_at > now() - interval '1 hour' ORDER BY created_at DESC OFFSET $2 LIMIT 1`, owner.UserID, max(perHour, 1)-1).Scan(&wait)
		if err == nil {
			return &RateLimitError{RetryAfter: max(time.Second, time.Duration(wait*float64(time.Second)))}
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("count ebook email deliveries: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM ebook_email_deliveries WHERE user_id = $1 AND created_at < now() - $2::interval`, owner.UserID, retention); err != nil {
			return fmt.Errorf("prune ebook email deliveries: %w", err)
		}
		d, err = scanDelivery(tx.QueryRow(ctx, `INSERT INTO ebook_email_deliveries (user_id, profile_id, id, content_id, file_id, destination_id, destination_name)
			VALUES ($1, $2, $3::uuid, $4, $5, $6, $7) RETURNING `+deliveryColumns,
			owner.UserID, owner.ProfileID, d.ID, d.ContentID, d.FileID, d.DestinationID, d.DestinationName))
		begun = err == nil
		return err
	})
	if err != nil {
		return Delivery{}, false, err
	}
	return d, begun, nil
}

// FinishDelivery records how a delivery ended; failure is empty when it was
// sent. One that already reads as interrupted stays so: a client may have
// stopped asking.
func (s *Store) FinishDelivery(ctx context.Context, owner Owner, id, failure string) error {
	state := StateSucceeded
	if failure != "" {
		state = StateFailed
	}
	if _, err := s.pool.Exec(ctx, `UPDATE ebook_email_deliveries SET state = $4, failure = $5, finished_at = now()
		WHERE user_id = $1 AND profile_id = $2 AND id = $3::uuid AND state = 'running' AND NOT (`+abandoned+`)`,
		owner.UserID, owner.ProfileID, id, state, failure); err != nil {
		return fmt.Errorf("finish ebook email delivery: %w", err)
	}
	return nil
}
