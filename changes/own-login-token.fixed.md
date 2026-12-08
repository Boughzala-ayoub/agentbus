- **A token of AgentBus with a prefix (`abe_` `abq_` `abr_` `abs_` `abt_`)
  never goes to a vendor as a credential**: on the tool's own login and
  through control's relay alike, a call that carries one in a credential
  header or query parameter is refused, and so is one that needs a
  credential and carries none. The turn's record says why. A call to a
  vendor carries no trailers. SECURITY.md lists what this does not cover.
