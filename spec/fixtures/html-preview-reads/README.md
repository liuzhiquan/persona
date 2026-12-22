# HTML preview reads

Which files beside an `.html` page its preview reads when the page's scripts and network are both on
(`docs/apple/ios.md` "File viewer", `docs/web/web.md` "HTML preview"). With either switch off the previews read as before.
The iPhone (`HTMLReadScope`) and the web (`web/src/lib/html-read-scope.ts`) replay `reads.json`.

## Rules

| Rule | Cases |
| --- | --- |
| The roots are the page's folder and the conversation's folder. | `same_folder_file`, `file_below_page`, `parent_sheet_inside_conversation_folder`, `page_outside_conversation_folder` |
| The conversation's folder is not a root when it is missing, relative, `/`, the home folder or above it, or when the computer's home folder is unknown. `~` is read against the home folder. | `parent_sheet_without_conversation_folder`, `conversation_folder_is_home`, `conversation_folder_is_file_system_root`, `conversation_folder_above_home`, `home_unknown`, `conversation_folder_with_tilde`, `conversation_folder_tilde_alone`, `conversation_folder_relative`, `conversation_folder_trailing_slash`, `conversation_folder_climbs_to_home`, `conversation_folder_is_page_folder` |
| The page's own folder is always a root, but when it is `/`, the home folder or above it only the files directly in it are read, not its subfolders (only `/` when the home folder is unknown). | `page_folder_is_home`, `page_folder_is_home_subfolder`, `page_folder_is_home_with_conversation_folder`, `page_folder_is_file_system_root`, `page_folder_is_file_system_root_subfolder`, `page_folder_above_home`, `page_folder_home_unknown` |
| A reference resolves from the folder of the file that makes it (the page, or a style sheet), percent-decoded, without its query or fragment. | `percent_encoded_space`, `encoded_slashes_climb`, `encoded_dots_climb`, `query_and_fragment`, `nested_sheet_reference` |
| A file is read only when it lies below a root, no folder or file name below that root starts with a dot, and its extension (any case) is one of `types`. | `outside_every_folder`, `climb_to_system_folder`, `hidden_folder_below_page`, `hidden_folder_below_conversation`, `hidden_file`, `not_a_web_type`, `upper_case_extension`, `nested_sheet_reference_outside`, `folder_reference` |

The computer confines the same read again with links followed (`file/download`'s `within`, `docs/protocol/protocol.md`);
these cases cover only what the apps decide from paths.

## Structure

- `reads.json`: `{"version": 1, "types": [...], "cases": [...]}`.
- `types`: the file extensions a page may load, compared case-insensitively. Each client's list must equal it.
- `input.page`: the page's path on the computer. `input.cwd`: the conversation's folder, or `null`. `input.home`: the
  computer's home folder, or `null`. `input.ref`: the reference as written. `input.dir` (optional): the folder of the
  file that makes the reference, when it is not the page's folder.
- `expected.roots`: the folders the page may read in, the page's folder first, each `{"folder", "subfolders"}` (`false`:
  only the files directly in it). `expected.path`: where the reference points. `expected.read`: whether the preview reads it.
- All paths are made up.

## Verification

- iPhone: `swift test --package-path apple/Packages/PersonaKit --filter HTMLReadScopeTests`
- Web: `cd web && npx vitest run src/lib/html-read-scope.test.ts`

## Adding a case

Add it to `reads.json` with a unique snake_case `name`, then run the commands above.
