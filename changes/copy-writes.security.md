- **Copy and Sandbox write only where the work belongs:** the copy, a private
  temp folder, the session's folders, redirected caches and each tool's own
  state. Your dotfiles, PATH folders and the shared /tmp are refused, and each
  refusal is recorded as `wall.refused` (SECURITY.md lists the limits).
