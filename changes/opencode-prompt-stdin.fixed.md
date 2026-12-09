- **OpenCode gets the prompt once, as written.** OpenCode 2.1.1 sent it to
  the model twice, quoted, so a message sent while its turn worked never
  reached it, and own replay never continued its sessions.
