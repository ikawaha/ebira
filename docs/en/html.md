---
title: HTML notes
tags: [guide, writing]
---
A figure or a page an AI writes in HTML can be kept as a note as it is, without turning it into Markdown: a figure drawn with inline SVG and CSS, or a page with a small script, like the artifacts of claude.ai.

## Making one

Only an AI can make an HTML note: it passes `body_format: html` to the MCP tool `create_ai_note` ([Using with AI](ai.md)). Ask, for example:

> Draw this design as a figure and write it as an HTML note in a collab notebook of ebira

A note cannot change between Markdown and HTML after it is made.

## How it looks

- In the web UI and the desktop app, the preview shows it as a page, scripts and all, with "HTML" under the title.
- The page follows the theme of ebira (light or dark): HTML that picks its colors with `prefers-color-scheme` changes with it.
- A link to a note in the page (`#note/<ID>`) opens the note. A link to a page outside asks first, showing its URL, and opens in a new tab. A link to a part of the same page (`#<id>`) scrolls to it.
- The TUI shows the text taken out of the HTML.
- Searches look in the text of the page, not in its tags or scripts.
- Titles, tags, marks, pins, the archive, the trash, moves and the history work as for Markdown notes.

## What it cannot do

- It loads nothing from outside: no libraries from a CDN, no images or fonts from elsewhere, no network. Put images in as SVG or `data:` URLs.
- The web UI and the TUI do not edit the body: the editor changes the title, tags and notebook only. Edit the file in another editor, and ebira follows it; an AI changes the body with `update_ai_note` as for Markdown.
- It cannot be written to Zenn.
- The find in the preview, the text size and the preview style do not apply to it.
- `y` copies the HTML source, without a title.

## How it is kept safe

The HTML runs in a frame without an origin: it cannot reach other notes or the API of ebira, nor act as you. It cannot reach the network either, so opening a note sends nothing outside.

Update the desktop app before you view HTML notes in it: in older versions, a script of the HTML can send the app messages, such as to restart the server.

## The file

The file of an HTML note has `body_format: html`, with the HTML as it is in `body`. A note without `body_format` is in Markdown.
