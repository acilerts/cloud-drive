package main

import "context"

func (s *Store) CreateWithID(ctx context.Context, n *Notification) error {
	return s.session.Query(
		`INSERT INTO notifications_by_user (user_id, id, kind, title, message, resource_id)
		VALUES (?, ?, ?, ?, ?, ?)`,
		n.UserID, n.ID, n.Kind, n.Title, n.Message, n.ResourceID,
	).WithContext(ctx).Exec()
}
