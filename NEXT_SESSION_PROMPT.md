# Prompt for next Claude Code session

> Copy-paste this as the first message in a fresh session.

---

Halo. Lanjutkan kerjaan FlowGreeks.

Sebelum apapun, baca berurutan:

1. `CLAUDE.md` — project north star
2. `HANDOFF.md` — last-session summary, blockers, next-step menu
3. `docs/reference/README.md` — index ke 11 file deep documentation per subsystem
4. `docs/PROGRESS.md` — phase + commit log

Lalu jalankan `git log --oneline -10` buat lihat state terakhir.

**Konteks singkat:**

- Backend FlowGreeks (Go + TimescaleDB + NATS) udah production-ready, defense-in-depth 7 lapis penuh
- Sesi sebelumnya nutup semua deep-review deferred items + hardening pass + final hardening pass + bikin folder `docs/reference/` (11 file, ~2.7k baris, semua diagram cited file:line)
- Hard-blocked di OPRA unlock buat live verification (Databento auto-locked vendor-side; recovery manual)
- Frontend mockup2/ adalah track yang paling produktif sambil nunggu

**Ground rules (durable, jangan ditanya ulang):**

- B. Indonesia buat chat casual, English buat code + commit
- Desktop only — jangan pernah saranin mobile/responsive
- Color discipline ketat: monochrome default, accent cuma kalau punya semantic meaning. Restrained shadcn aesthetic
- Tickers locked: SPX + NDX
- Solo dev, user push manual — JANGAN `git push`
- Autonomous mode: gas aja sampai kelar, jangan minta izin per-step
- Module path `flowgreeks` lokal

**Yang gue mau lo lakuin sekarang:**

Kasih ringkasan 3-4 baris tentang state terakhir, terus tanya: mau lanjut **(a) frontend mockup2/**, **(b) nunggu OPRA + kerja defensive backend lain**, atau **(c) sesuatu di luar list di HANDOFF.md**.

Jangan mulai nulis kode sebelum gue konfirm direction.
