## 0.4.7

- A source that is slow to answer no longer starts in a lower picture than it has: the best quality is waited for a little longer. And when the player renews a stale link, the quality that was playing is no longer kept as if it had been chosen.

## 0.4.6

- A «Continue» card in the browser goes on through the sources with the same voice until one plays. Before, it gave up after the first ones it found.

## 0.4.5

- A «Continue» card in the browser starts another source in the same voice when the remembered one does not play, from the same place, as a tap on an episode does. A source just picked by hand is still played alone.

## 0.4.4

- An episode starts sooner when its source does not play. A source that refused the title lately is passed over at once, and the others in the same voice are asked together instead of one after another.
- A notice that the rights holder closed a title is no longer offered as a voice-over. When a source has nothing else, the picker opens the next one by itself. A source that refused the title lately is not the one it opens first.
- Names of sources, voices and episodes come without HTML tags.

## 0.4.3

- Search in the browser lists films and series to watch online under what the library has. While another addon's own search block finds the same titles, only that one is shown. Needs Antresol 0.8.121.

## 0.4.2

- A source that gives another video in place of the one asked for, the same file for every episode, is passed over and left alone for half an hour, two hours at most. It is told by the file itself: the first film with such a file may still play until the file is known.
- A source that refused its video a moment ago is not started again by itself from the app's quick button: the list of sources opens instead.
- The ready block for compose.yml names Lampac 1.94.0, checked on a clean machine. A Lampac that already runs is not touched.

## 0.4.1

- An account or a proxy changed on the settings page is in force for titles you have already opened within a few seconds, not hours later, and sources refused before the change are tried again.
- Changing `init.conf` from the page keeps the comments around what it takes out, keeps a login beside a token, and puts the old text back when the disk is full. A source whose account is removed goes back to Lampac's own default instead of staying on.
- The page says when Lampac does not list the source you have added: its name may be misspelled. It also says that the proxy carries the lists and links of a source, not the video.
- When Lampac refuses your account, its sources are no longer taken for broken ones, so they are suggested again as soon as the account is put right.
- A source's cookies no longer go to other sites under the same country suffix, such as `com.ua` or `co.uk`.
- A player that stops reading a stream does not hold up the others.
- The app's search no longer shows titles above the profile's rating limit.
- A title added to the library gets its online place however long the watch history is.
- On the settings page «Connection to Lampac» no longer sticks to the text above it.

## 0.4.0

- Accounts of Lampac's sources and a proxy are set on the Online settings page. They are kept in Lampac's own `init.conf`, which applies them by itself and keeps them through its updates; the rest of the file stays as it is. This needs a folder shared between Antresol and Lampac: two lines in compose.yml, see the README. Without it everything works as before.

## 0.3.5

- A source that refuses its video is remembered across restarts, and is left out of suggestions longer each time it refuses again: half an hour, two hours, eight, a day. Once its video plays, it is suggested as before. It stays in the list of sources all the while.

## 0.3.4

- The ready block for compose.yml names Lampac 1.93.2, checked on a clean machine. A Lampac that already runs is not touched: to update it, put the new number in compose.yml and run `docker compose up -d`.
- The README says how to keep Lampac's own settings through an update.

## 0.3.3

- "Other source" opened in the player marks the episode, source and voice-over that play now, not the ones played before.

## 0.3.2

- A source picked by hand is remembered for the title only once it plays, and a tap on an episode whose source does not start goes on with the next one in the same voice-over. Needs Antresol 0.8.117; an older server works as before.
- A source picked with "Other source" in the player takes the place of the one remembered for the title.

## 0.3.1

- A source that does not answer no longer holds up the others: up to three are asked at a time, so the Play button knows what it can play sooner. The source you used last for the title is still asked first.

## 0.3.0

- A new episode of a series starts in the voice-over you watched the last ones in, wherever you watched them: in the library or online. Needs Antresol 0.8.111; an older server works as before.

## 0.2.9

- A source that gives the first seconds of a film and refuses the rest is recognised before the player opens: the first eight segments are checked, not one.
- A film that broke off in its first five seconds is not taken for one you have begun.

## 0.2.8

- A source that cannot open its stream is not suggested for ten minutes either, so what the Play button says is what plays.

## 0.2.7

- A source that lists a film but refuses its video no longer opens a player with an error: Play takes the next source by itself, and the one that refused is not suggested for half an hour. It stays in the list of sources.

## 0.2.6

- Play can start a title from an online source by itself: before you press it, the addon tells the server which quality and voice-over its sources have. The source and voice-over you used last for the title come first.
- Requires core 0.8.107 or newer.

## 0.2.3

- Sources that only work from a Lampa client are no longer offered: a source that answers it needs one is hidden for a day.
- The tracking scan finishes within its deadline: sources are asked two at a time with their own time limit, the slow ones first next time.

## 0.2.2

- Streams from CDNs that drop a Windows browser play again: the addon sends a Linux browser User-Agent, as Lampac 1.93.1 does for its stream headers.

## 0.2.1

- Streams that refuse a request without a Referer now play: the stream's own origin is sent.

## Family and TV

- Under a Family profile, what the Family watches reaches its members, and a member's own marks come from the member's own watching only. When a Family is deleted, the rows it carried become its members' own.
- The online player's «Continue on TV» button sends the title being played to a TV. It appears once the server gives the play reference.
- Under a Family, the source picker names the Family's place («Continue from 1:05 · Family») and offers the profile's own mark («Back to my mark · S1 E2 0:43»), which restores the mark and plays from it. When there is no mark, the picker says so and drops the button.
- New hooks `family.of`, `family.recent` and `family.adopt`: where the profiles the server names stopped in a title, their recent titles (a title whose newest row reached the library is left to the library), and a profile taking a place over from another profile or from a TV. They read a profile's own records only; another profile's restore never reaches the owner's mark.
- A series remembers its voice-over; when the source no longer lists it, the quick run asks to pick instead of choosing another one.
- Requires core 0.8.44 or newer.

## Release

- The release assets are built by GitHub Actions from the tag, as for the torrents addon: the build and the tests (Go and web) run on the core the manifest's `minCore` names.
