package session

func lastID(s *Session) string { return s.Messages[len(s.Messages)-1].ID }
