# SyncForever

## The window's look

The whole window is `internal/ui/index.html`. Its look is decided once, in the named values at the
top of the stylesheet (everything above `/* ---- end of the look ---- */`): colours, text sizes,
spaces, corners, heights, shadows and the one gradient. The rest of the page uses only those names.

- Don't invent a value outside that block. If nothing fits, add a name there first, or do without.
- Use a class, not `style="..."` or `.style.` in the script. Show and hide with `hidden`.
- Labels are in sentence case, never all capitals.
- Times are worded with `core.ShortWhen` ("Today, 21:58") and places with `core.PlaceName`.
- `go test ./internal/ui/` (`look_test.go`) fails, with the line, when something goes round the names.

After any change to the window, look at it in a browser at about 664x560 and at 390px wide.
Wording stays plain and friendly: the people using it are players, not technical users.
