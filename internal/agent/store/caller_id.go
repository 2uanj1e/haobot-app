package store

import "context"

func (s *Store) ResolveCaller(ctx context.Context, id int64, number string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE calls SET number=?,peer=? WHERE id=? AND number=''`, number, NormalizePeer(number), id)
	return err
}
