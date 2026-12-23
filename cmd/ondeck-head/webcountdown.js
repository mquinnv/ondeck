// swDuration and swCountdown follow the lobby's formatDuration and
// swCountdown. Both web pages carry this file, so they cannot drift apart.
// swDuration is m:ss under an hour, then XhYm.
function swDuration(sec) {
  sec = Math.max(0, Math.floor(sec));
  if (sec < 3600) return Math.floor(sec / 60) + ':' + String(sec % 60).padStart(2, '0');
  return Math.floor(sec / 3600) + 'h' + Math.floor((sec % 3600) / 60) + 'm';
}
// swCountdown is how far off at (Unix seconds) is from now (milliseconds):
// "due" once it has passed and days past a day. The page works it out so that
// the server's payload does not change every second.
function swCountdown(at, now) {
  const sec = at - now / 1000;
  if (sec <= 0) return 'due';
  if (sec < 86400) return swDuration(sec);
  const days = Math.floor(sec / 86400);
  return days < 10 ? days + 'd' + Math.floor((sec % 86400) / 3600) + 'h' : days + 'd';
}
