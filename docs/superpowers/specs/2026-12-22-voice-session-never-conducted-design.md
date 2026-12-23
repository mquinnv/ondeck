# The voice session is never conducted to

Status: approved by Michael, 2026-12-22.

**Why.** The voice conductor's own session goes idle after every turn of a
call. The lobby read that as "waiting on you" and conducted to it.

**Approach (picked).** The existing `@claudemux_voice` mark
(`swSession.VoiceConductor`) is the status. It is automatic, lasts as long as
the session and has no key.

Rejected: an automatic defer (borrows a group and a blocker the session does
not have, and `d` clears it); matching the name `voice` (can hit an unrelated
session).

**Behaviour**

- Never conducted to. `waitingQueue` leaves it out, whatever its state, FIRST
  mark or closing phase. The lobby, Next, the arrival card, waiting counts,
  glasses and web remote all read that queue.
- Never conducted away from. A turn starting in the voice session is not a
  hand-back, in the lobby's conductor and in the browser's port of it. Leaving,
  Next and a fresh defer still move the user. Leaving never snoozes it.
- A `VOICE` badge in the lobby row, the web remote and the status page, when the
  row has no closing or deferred badge.
- Idle, its state is not drawn in the "your turn" colour and the status page does
  not count it as waiting. A question, permission prompt or blocking dialog in it
  keeps the colour, so it is visible, but is still not conducted to.
- It stays in the main list. The phone's status list shows it under Working.

**Non-goals.** A key to toggle it; changing what voice offers on a call;
changing defer or sleep on this session.
