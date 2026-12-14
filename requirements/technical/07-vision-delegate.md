# Vision through delegate

Design for REQ-CF-8 and REQ-CF-9. The public behavior is the feature file.

## Where the bytes go

`expandChatFiles` adds an `input_image` part for the newest attached picture when the chat model can see and the setting is "Into the chat" (the default). That message also keeps the path. An older picture, and every picture when the setting is "Through delegate" or the chat model cannot see, keeps only its path plus a hint that tells the model to call `delegate` with `image` set to that path and `task` set to the question. A sound is still included when the chat model can hear.

Only the newest picture travels as bytes. Re-sending every attached picture on every later turn would make a long conversation expensive, and the path is enough to ask again through `delegate`.

The journal stores the path trailer, as before. A delegate tool result stores the text answer. Image bytes are not written into either.

## Which model looks

Seeing is a switch on the chat model. Delegate profiles stay on the Settings endpoint and are not that switch. A delegate call with an empty `image` still uses the profile model on Settings.

A delegate call with a path uses the chat model that has seeing on, on that model's provider, in one isolated request: no tools, no conversation, the question plus the image. `profile` is unused on that call. The reply is text. The same path can be sent again with a new question.

When seeing is off, the call returns an error and sends no bytes. The path stays available for tools.

## Limits

The picture must be a readable image file within the existing 4 MiB image limit. The isolated call waits up to 180 seconds. A text delegate is unchanged.

## The question

The isolated call's task is the latest user message, with the file trailer removed. A task the chat model wrote is not substituted for that message. Earlier user and assistant text from the conversation is passed as context, along with the context argument, so a fact the question depends on is present. The delegate is told to answer at the level of that question.

## The picture quality

One setting, `picture_quality` (50..100, default 90), is the JPEG quality for every shared or pasted picture: the browser re-encodes screen and camera frames with it, and the native capture paths (`screen_darwin.go`, `screen_windows.go`, the Linux portal's `jpegenc`) use the same value. It is not per purpose, so a detail visible in one place is visible in the others.

100 is the highest JPEG quality, not a lossless picture. A truly lossless option would need PNG, which costs several times the bytes for a screen frame.
