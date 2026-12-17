# gpg-signing-unlock

> Commits are signed with a passphrase-protected GPG key; the desktop pinentry times out if the user isn't watching

This repo signs commits with GPG key C9E4CB82364447DE (Jordan Keith <jordan@itctsv.com>). The commit.gpgsign, user.name and user.email settings are repo-local. The key has a passphrase. gpg-agent caches it for about 10 minutes (default TTL). Without a cached passphrase, `git commit` pops a pinentry-gnome3 dialog on the desktop, which timed out once when the user wasn't watching.

**How to apply:** Before committing, tell the user a passphrase prompt may appear. If signing fails with "Timeout", stop and ask them to run `echo test | gpg --clearsign > /dev/null` in a terminal, then retry. Never bypass signing. Related: [[project-ground-rules]].
