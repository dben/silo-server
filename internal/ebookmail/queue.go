package ebookmail

import (
	"context"
	"errors"
	"fmt"
	"io"
)

// turn is an account's place in the queue: one of its books is sent at a time.
type turn struct {
	busy  chan struct{}
	users int
}

// waitTurn waits until the account has no other book being sent by this server
// and a slot is free. One account's books wait for each other, so they can't
// hold every slot. It gives up when ctx ends or the server stops.
func (s *Service) waitTurn(ctx context.Context, userID int) (release func(), err error) {
	s.mu.Lock()
	t := s.turns[userID]
	if t == nil {
		t = &turn{busy: make(chan struct{}, 1)}
		s.turns[userID] = t
	}
	t.users++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if t.users--; t.users == 0 {
			delete(s.turns, userID)
		}
	}
	if err := s.acquire(ctx, t.busy); err != nil {
		leave()
		return nil, err
	}
	if err := s.acquire(ctx, s.slots); err != nil {
		<-t.busy
		leave()
		return nil, err
	}
	return func() {
		<-s.slots
		<-t.busy
		leave()
	}, nil
}

func (s *Service) acquire(ctx context.Context, slot chan struct{}) error {
	select {
	case slot <- struct{}{}:
	case <-s.stop:
		return ErrStopping
	case <-ctx.Done():
		return ctx.Err()
	}
	// Both may have been ready.
	select {
	case <-s.stop:
		<-slot
		return ErrStopping
	default:
		return nil
	}
}

// errReadsBusy fails a send while earlier reads have not returned.
var errReadsBusy = errors.New("earlier reads of books have not returned: a media mount may be hung")

// open opens the book and passes its content through a pipe. A media mount
// that stops answering then holds the goroutine that reads it, up to readSlots
// of them, while the send can give up. Closing the returned content ends the
// read.
func (s *Service) open(ctx context.Context, book Book) (*OpenBook, error) {
	select {
	case s.reads <- struct{}{}:
	default:
		return nil, errReadsBusy
	}
	openCtx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	type result struct {
		book *OpenBook
		err  error
	}
	opened := make(chan result, 1)
	reader, writer := io.Pipe()
	go func() {
		defer func() { <-s.reads }()
		defer func() {
			if r := recover(); r != nil {
				err := fmt.Errorf("reading the book panicked: %v", r)
				select {
				case opened <- result{err: err}:
				default:
				}
				_ = writer.CloseWithError(err)
			}
		}()
		source, err := book.Open(openCtx)
		if err != nil {
			opened <- result{err: err}
			return
		}
		defer func() { _ = source.Content.Close() }()
		opened <- result{book: &OpenBook{Name: source.Name, ContentType: source.ContentType, Size: source.Size, Content: reader}}
		_, err = io.Copy(writer, source.Content)
		_ = writer.CloseWithError(err)
	}()
	select {
	case r := <-opened:
		return r.book, r.err
	case <-openCtx.Done():
		_ = reader.Close()
		return nil, openCtx.Err()
	}
}
