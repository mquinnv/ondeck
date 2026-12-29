# The room test

It shows whether earshot can tell two people apart in your room, and hears when it is called. It takes
about 25 minutes, and 17 of those are recorded. Both people have to agree to the recording.

## 1. Build

In the `earshot` folder:

```sh
swift build -c release --disable-keychain
alias earshot="$PWD/.build/release/earshot"
```

Use the same terminal window for everything below.

## 2. Enroll both people

Choose the microphone in System Settings, Sound, Input, and do not change it until the test is over. Sit
where you usually sit. Each person reads three short passages:

```sh
earshot enroll alex --owner
earshot enroll sam
```

Put your own names in place of `alex` and `sam`. `--owner` is for the one who runs the sessions. The first
time, this downloads the speech models, and macOS asks whether the terminal may use the microphone.

## 3. Record

Have the game on, as loud as usual.

```sh
earshot bench record /Users/Shared/earshot-room-test
```

It says what it will record and waits for you to type `yes`. Then there are three parts, and each starts
when you press Return:

1. The first person reads 70 short lines. A new one appears every 5 seconds. If you stumble, let it go
   and read the next one.
2. The second person reads 70 others.
3. You both just talk for 5 minutes. Now and then a sentence appears for one of you to read aloud.

The folder must be new or empty. It cannot be inside a git repository or a folder copied to a cloud
service. If your home folder is itself a git repository, nothing inside it will do, but the folder above will.

**To stop,** press Control-C. What was recorded until then is deleted.

## 4. Score

```sh
earshot bench score /Users/Shared/earshot-room-test
```

This takes a minute or two and prints numbers only. Close other heavy programs first, or the time to
answer will look worse than it is. Do not enroll anyone again between recording and scoring.

If it wakes during ordinary talk, delete the recording and record again with `--hey` at the end of the
`record` command. Every line then begins with "Hey Claude", and nothing else counts as a call.

## 5. Delete

```sh
earshot bench delete /Users/Shared/earshot-room-test
```

Do this as soon as the numbers are written down. If the Mac crashed while recording, do it too.

## What stays where

| What | Where | Until |
|---|---|---|
| The recording, and the times and numbers of the lines | The folder you named | `earshot bench delete` |
| Voiceprints, names and labels | `~/.local/state/ondeck/earshot` | `earshot forget NAME` for each person |
| Speech models | `~/Library/Application Support/ondeck/earshot/Models` | You delete them |

All of it stays on this Mac, and earshot sends none of it anywhere. The first two can be read only by your
account and are left out of Time Machine backups. Scoring does not save the settings it chooses.

## Results

Numbers only: no names, and nothing anybody said.

| Measure | To pass | Result |
|---|---|---|
| Right person | at least 95 of 100 | |
| Wrong enrolled person | at most 1 of 100 | |
| Called and noticed | at least 95 of 100 | |
| Woke during ordinary talk | 0 | |
| Median seconds from end of speech to answer | at most 1.5 | |
| "Stop" obeyed, each person | no mark, of 5 | |
| "Quiet" obeyed, each person | no mark, of 5 | |
| Pieces that ran over two lines | no mark | |
| Distance and margin chosen | | |
