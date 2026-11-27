# Releasing vandag-tui

The Homebrew formula (`Formula/vandag-tui.rb` in `nuan-grobbelaar/homebrew-tap`)
builds a tagged commit from source over https, the same way the lazycmd
formula does. To release:

1. Make sure `main` is green (`make test`, CI).
2. Tag and push:
   ```bash
   git tag -a v0.2.0 -m "vandag-tui v0.2.0"
   git push origin main v0.2.0
   ```
3. In the tap repo, update `Formula/vandag-tui.rb`:
   - `tag:` to the new tag;
   - `revision:` to the tagged commit, from `git rev-list -n1 v0.2.0`.
4. Check and push the formula:
   ```bash
   brew style Formula/vandag-tui.rb
   brew audit --formula Formula/vandag-tui.rb
   git commit -am "vandag-tui v0.2.0" && git push
   ```
5. Install it: `brew update && brew upgrade vandag-tui`, then
   `vandag-tui --version`.

The formula passes `-X main.version=<version>` so `vandag-tui --version`
reports the tag.

While the repo is private, every machine that installs it needs GitHub
credentials for https in its git credential helper (see `tui/README.md`).
