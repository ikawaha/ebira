---
title: Images and files
tags: [guide, writing]
---
While editing, paste an image or another file, or drop one onto the editor, to add it to the note. The body gets a reference like these at the cursor: an image shows in the body, and another file, such as a PDF, becomes a link.

```
![description](<note ID>.assets/<name>.png)
[report.pdf](<note ID>.assets/report.pdf)
```

- Images and files are kept in the folder `<note ID>.assets/` next to the note, and move, go to the trash and are deleted with it.
- The images shown in the body are PNG, JPEG, GIF and WebP. Other files may be of any type. Each may be up to 50 MB.
- Clicking a link opens a PDF in a new tab, and downloads another file. In the desktop app, any file is saved in the Downloads folder (with a number, as in "name 2", when the name is taken).
- A new note takes images and files before it is saved too. They stay in the page, and the preview of the editor shows the images, until the note is saved: then they are added to it, and the references in the body change to where they are. Cancel adds none. A file that cannot be added is told, and the note, made by then, stays open in the editor to add it again.

## Setting the size of an image

Write a space and `=WIDTHxHEIGHT` (in pixels) after the path of an image to show it in that size, as Zenn writes it.

```
![alt](<note ID>.assets/figure.png =300x)      300 wide, in its proportions
![alt](<note ID>.assets/figure.png =x200)      200 high
![alt](<note ID>.assets/figure.png =300x200)   300 wide and 200 high
```

- It is no larger than the column and 70% of the height of the screen; when it does not fit, it is made smaller in its proportions.
- This way of writing is ebira's and Zenn's: other places that show Markdown, such as GitHub, do not show it as an image. To have the size there too, write HTML: `<img src="<note ID>.assets/figure.png" width="300">`.
- Zenn takes the width alone (`=300x`) ([Writing to Zenn](zenn.md)).

## Viewing large images

Images in the body are shrunk to fit the width of the pane and 70% of the height of the screen (small images are not enlarged). Over an image shrunk this way, the pointer becomes a magnifier; click to open the image in a viewer over the whole window.

- The image first fits the window; clicking it (or the magnifier button) switches it to its actual size and back. At its actual size, one pixel of the image takes one pixel of the screen, with the point clicked kept under the pointer, and you scroll around it.
- When the note has more images, ← and → or the buttons at the top go to the one before or after.
- The save button downloads the image (the desktop app saves it in the Downloads folder).
- Esc, the × button or a click outside the image closes the viewer.
- An image in a link opens the link when clicked. Images in the preview of the editor open in the viewer too.

## Checking files

"Check files" in the gear menu lists the images and files no note uses, and the references to files that do not exist. Choose some to delete.

- It shows how large the unused files are in all, and how large the chosen ones are.
- Files added within the last hour, which may belong to a note being edited, and files only earlier versions of notes (the history) refer to, which putting such a version back needs, are not chosen at first. The history is dropped after about 30 days, and then such files are unused like the others.
