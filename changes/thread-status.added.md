- **Sessions have a status:** working, waiting-for-approval, answered,
  input-required, failed, rejected or stopped. Set one with
  `POST /api/v0/sessions/{id}/status`; an asker hears each final one once.
