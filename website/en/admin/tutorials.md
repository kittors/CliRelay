# Guides

Portal & Users → Guides. The first question after people get a key is how to use it. Put guides in the portal and they can follow along by themselves: the commands already contain their address and key.

<Shot name="tutorials" alt="The Guides page: every guide with its switches on the left, what people see on the right">

1. **Who sees it**: two switches per guide, one for the portal and one for the key lookup. They take effect at once.
2. **Order**: people see the guides in this order, from top to bottom.
3. **What people see**: switch to Phone to check it there too.
4. **Change it**: built-in guides cannot be edited, so copy one first. Your own have Edit.
5. **More**: move up or down, duplicate, delete.

</Shot>

## The two built-in guides

| Guide | For |
| --- | --- |
| Codex through magpie | most people. A small tool takes the address and the key in one step, and models can be switched inside Codex |
| Codex on its own | people who would rather not install anything else. One configuration file, and a list of models they fetch again when it changes |

Both cover the Codex command line and the desktop app, starting from the download. They come in English, Chinese and Russian, following the language each person uses, and are updated with the panel.

Each side shows ten guides at most. With none chosen, people see "No guides yet". To remove the page altogether, turn off Guides in [Portal settings](/en/admin/portal-settings#features-what-the-portal-has).

## Write your own

Press New guide and start from scratch or from a copy of a built-in one. You write on the left and see the result on the right.

<Shot name="tutorial-edit" alt="Editing a guide: the text on the left, the preview on the right">

1. **Title and summary**: what people see when they choose a guide.
2. **Insert**: puts in an example whose words you then change.
3. **Reader's details**: becomes each reader's own address, key and a model they can use.
4. **Text**: a line starting with `##` begins a new, numbered step. Paste or drop pictures straight in.

</Shot>

Save it first, then turn its switches on in the list. Only then can people see it.

### What you can write

The text is Markdown, with a few additions:

| Write | People see |
| --- | --- |
| `## Title` | a new step |
| `::: tabs`, `== macOS`, `:::` | tabs, so that macOS, Windows and Linux each get their own text. Their own system comes first |
| `::: links`, `- [Name](address) note`, `:::` | a row of downloads |
| `> [!NOTE] Title` | a note. Use `[!WARNING]` to make it stand out |
| <code v-pre>{{base_url}}</code>, <code v-pre>{{key}}</code>, <code v-pre>{{model}}</code> | their own API address, key and a model they can use |
| <code v-pre>{{import:magpie}}</code> | the Add to magpie button |

The screen shows only the two ends of the key, while a copy carries all of it, so a screenshot gives nothing away.

A picture may be 3 MB at most; screenshots are made smaller automatically. When two people edit the same guide, whoever saves second is told first, and nothing is overwritten silently.

## Who can change this page

The same people as for [Portal settings](/en/admin/portal-settings#who-can-change-this-page): whoever holds the tenant settings permissions.
