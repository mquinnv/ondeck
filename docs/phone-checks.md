# Checking the conductor screen on an iPhone

Ten short checks, about ten minutes, for what only a real iPhone, a real voice and a real room can
show. Do them in order. Write down the number of any that goes differently, and what you saw.

**Before you start**

- The new version is installed on the Mac, and the lobby is running.
- For checks 6 to 10, [Hold to talk is set up](../README.md#setting-up-hold-to-talk), and you use the
  `https://` address throughout. Without that, do checks 1 to 5 at the ordinary address.
- Turn the iPhone's volume to the middle and silent mode off. Use no headset.
- No [standing permission](../README.md#asking-voice-to-do-something) is needed. If one is in force, what it covers
  runs without a yes, on the phone too; the requests below are not of that kind. Withdrawing one from the
  phone has to wait until the conductor has finished working, and a spoken "stop" may need a tap on Send.
  At the desk, `ondeck-head voice revoke --all` works at any time.

The requests only make and remove an empty tmux session called `phone-test`.

## Typing and reading aloud

1. **Put it on the home screen.** In Safari, open `/remote#conductor` at your lobby's address. Tap
   Share, then Add to Home Screen, and open it from there. Enter the token when it asks.
   *You should see* the conductor's conversation and the word "Ready". If no conductor is running,
   tap **Start the conductor** and wait for "Ready".

2. **A reply is read aloud.** Turn on **Read aloud**. Type "What is waiting for me?" and tap Send.
   *You should see* your message with **Undo** for two seconds, then "Working…", then the
   answer. *You should hear* all of the answer, once.

3. **Stop.** Type "Tell me about every session, in detail" and send it. While it is being read, tap **Stop**.
   *You should hear* silence at once, and nothing more of that answer.

4. **The lock screen.** Send "What is waiting for me?" again. When the reading starts, lock the
   phone. Wait five seconds, unlock it and go back to the page.
   *You should hear* the voice stop when you lock. Then send "How many sessions are working?".
   *You should hear* the answer without turning anything on again.

5. **A yes counts only after the read-back.** Send "Use tmux to make an empty session called
   phone-test". While it says "Working…", type "yes" and tap Send.
   *You should see* that Send does nothing and your "yes" stays in the box. When the conductor has
   read the command back and asks, compare what you hear with the screen: nothing may be missing.
   Then tap Send. If the page first shows you the new reply, read it and tap Send again.
   *You should see* it say that it is done. Send "How many tmux sessions are called phone-test?".
   The answer should be one.

## Hold to talk

6. **The first hold.** Hold the **Hold to talk** button. The iPhone asks whether the page may use the microphone:
   allow it.
   *You should see* "The microphone is allowed now", and no orange dot at the top of the screen. If the
   page is already listening, let go; that is fine too. Then hold once more: a microphone that is slow to
   start can show the same message a second time. After that every hold should listen. Note it if a third
   one doesn't.

7. **A long hold, then the answer aloud.** Close the page completely (swipe it away) and open it from the
   home screen again. Touch nothing else. Hold the button, wait for "Listening", and say slowly, for about ten
   seconds: "I would like to know which of my sessions have been working the longest today." Let go.
   If "The microphone is allowed now" comes up instead, hold again, twice at most.
   *You should see* the orange dot go out when you let go, and your words with **Undo**. If they wait
   in the box instead, tap Send and note it. *You should hear* the answer, with no "Tap to hear the reply",
   as loud as in check 2 and from the same loudspeaker. Note whether the iPhone asked about the microphone again.

8. **Short words.** Make four holds. After each, look at the words in the box, then delete them. **Send none of them.**
   - "No", said the moment "Listening" appears
   - "Yes", said the moment "Listening" appears
   - "No", said after holding silently for ten seconds
   - "Yes", said after holding silently for ten seconds

   *You should see* the word you said each time. "Yes" waits in the box with "Check the words, then
   tap Send"; it must never go out by itself. "No" waits too if the conductor's last answer asked you
   something, and otherwise shows **Undo**: tap that. Note any wrong word, and which hold it was.

9. **A spoken yes waits for your tap.** Hold and say "Please close the tmux session called phone test". Those
   words wait too, because of the "please": check them and tap Send. When the conductor has read the command
   back and asks, hold and say "Yes, do it".
   *You should see* the words wait in the box, and nothing happen for as long as you leave them there.
   Tap Send. *You should see* it say that the session is closed. Then ask "How many tmux sessions are
   called phone-test?". The answer should be none.

10. **Changing your mind.** Hold, say anything, and slide your finger off the button before you lift it.
    Then hold again, say anything, and lock the phone while you are still holding.
    *You should see* the orange dot go out both times, and nothing sent.
