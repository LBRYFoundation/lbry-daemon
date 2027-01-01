# Sync fixtures

Recorded from lbrynet 0.113.0 (lbry-sdk, Python) on a wallet made for the purpose. Nothing here is a real
wallet: the recovery phrases are the published BIP39 test vectors, and the channel key was generated for this
and never used. The password is `hunter2`.

| File | What it is |
|---|---|
| `wallet_before` | The wallet file as lbrynet wrote it. |
| `hash_before.txt` | `sync_hash` of it, asked after a restart. |
| `packed_before.txt` | The `data` of `sync_apply {"password": "hunter2"}` on it. |
| `packed_before.json` | That data decrypted and decompressed: the text lbrynet packed. |
| `incoming.txt` | Sync data from "another device", made with lbry-sdk's `better_aes_encrypt`: the same account renamed and newer, with a channel key under an old-style name; a second account; and three preferences (one newer, one older, one new). |
| `wallet_after` | The wallet file after `sync_apply` with `incoming.txt`. |
| `hash_after.txt` | `sync_hash` of that, asked after a restart. |

The hashes are asked after a restart because lbrynet hashes its preferences in the order they were set in the
running process, and writes the file sorted: its own hash of an unchanged wallet moves when it restarts.
