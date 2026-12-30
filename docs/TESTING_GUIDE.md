# CrawlSync Manual Testing Guide

Test every feature from the **dashboard** in your browser. The terminals are only for starting programs and for breaking things on purpose. It takes about 30 minutes.

## What you need open

| Marker | Used for | Parts |
| :--- | :--- | :--- |
| 🌐 **Browser** | The dashboard, `http://127.0.0.1:8081/`. You do almost everything here. | All |
| 🟦 **T1** | The test website. Leave it running. | All |
| 🟩 **T2** | The CrawlSync server, which runs the dashboard. In Part 5 it is the coordinator. | All |
| 🟨 **T3** and 🟧 **T4** | The two workers | 5 only |
| 🟪 **T5** | Crashing a program, damaging a file, and cleaning up | 3, 5 and 6 |

T1 to T5 are PowerShell windows, or tabs in Windows Terminal. Start with T1 and T2, and open the others when a step needs them. Run this first in each one, with your own folder path:

```powershell
cd "D:\College\Sem 5\CrawlSync"
```

Test output goes to `data\manual\`, which Git ignores.

---

## Part 1: Start everything

**1.1 Build the program** · 🟩 T2

```powershell
go build -o data\manual\crawlsync.exe .\cmd\crawlsync
```

✅ No output means it worked.

**1.2 Start the test website** · 🟦 T1

```powershell
python testsite\server.py --port 9000 --delay 1
```

✅ Shows `Server URL: http://127.0.0.1:9000/`. Every page takes 1 second on purpose, like a slow website.

**1.3 Start the dashboard** · 🟩 T2

```powershell
.\data\manual\crawlsync.exe --serve --allow-local --port 8081 --dir data\manual\dash\pages --checkpoint-dir data\manual\dash\checkpoints
```

**1.4 Open it** · 🌐 Browser: `http://127.0.0.1:8081/`

✅ The badges at the top say **Idle** and **Standalone**.

---

## Part 2: Crawling

Everything in this part is in the 🌐 **Browser**. For each test:

1. Click **Start crawl** in the bar at the bottom.
2. Fill in the form with the values from the test. Leave the other fields alone.
3. Click **Start session**, wait for the **Completed** badge, and compare the cards.

**Before every new crawl, refresh the page.** The form remembers your last values, and refreshing brings back the defaults. Check that **Resume from checkpoint** and **Retry failed URLs on resume** are both unticked, unless the step tells you to tick them.

**2.1 Crawl the whole site**

| Field | Value |
| :--- | :--- |
| Seed URL | `http://127.0.0.1:9000/` |
| Max pages | `100` |
| Max depth | `6` |

✅ After about 25 seconds: Discovered **42**, Completed **38**, Failed **4**. The 4 failures are broken links placed there on purpose.

**2.2 Look at the results**

- In **URL explorer**, filter by **Failed**. ✅ Four rows with code 404.
- Change the sort order and page size, and use the page arrows.
- Press **Ctrl+B** to collapse the sidebar.

**2.3 Run the other tests**

| # | Tests | Seed URL | Other fields | ✅ Expected |
| :--- | :--- | :--- | :--- | :--- |
| a | One worker | `http://127.0.0.1:9000/` | Workers `1`, Domain delay `0` | Completed 10. Note the **Elapsed** time, about 11 s. |
| b | Eight workers | `http://127.0.0.1:9000/` | Workers `8`, Domain delay `0` | Completed 10, but in less than half the time |
| c | Depth limit | `http://127.0.0.1:9000/` | Max depth `0` | Completed 1 |
| d | Page limit | `http://127.0.0.1:9000/` | Max pages `5` | Completed 5 |
| e | No duplicates | `http://127.0.0.1:9000/fixtures/duplicate-test/index.html` | none | Completed 4. T1 shows `shared.html` requested only once, although several pages link to it. |
| f | Server error | `http://127.0.0.1:9000/status-500` | Max retries `0` | Completed 0, Failed 1 |
| g | `robots.txt` is obeyed | `http://127.0.0.1:9000/robots-blocked.html` | none | Failed 1. Its message in **URL explorer** starts with `robots.txt disallowed`. Blocked pages count as Failed. |
| h | Retry after an error | `http://127.0.0.1:9000/flaky-503` | Max pages `1` | **Retrying** shows 1 for a moment, then Completed 1. **URL explorer** shows `attempt 2`. |
| i | Retry after "slow down" | `http://127.0.0.1:9000/rate-limited-429` | Max pages `1` | Completed 1. **URL explorer** shows `attempt 1`. |
| j | Polite spacing | `http://127.0.0.1:9000/paced-index.html` | Max pages `5`, Max depth `1`, Domain delay `2000` | Completed 5. In T1, 3 pages arrive quickly and the last one about 2 seconds later. |

Tests h and i fail on purpose only the first time. To repeat them, restart the test website in 🟦 T1.

---

## Part 3: Pause, stop, crash and resume

**3.1 Use the controls** · 🌐 Browser. Start the crawl from step 2.1 again, then click these while it runs:

| Click | ✅ Expected |
| :--- | :--- |
| **Pause** | Requests already running finish, then the numbers stop changing |
| **Save checkpoint** | A message says the checkpoint was saved |
| **Resume** | The numbers move again |
| **Stop** | After you confirm, the badge says **Stopped** |

**3.2 Continue the stopped crawl** · 🌐 Browser

Click **Start crawl**, tick only **Resume from checkpoint**, and click **Start session**.

✅ It carries on instead of starting from zero, and ends with 42 / 38 / 4.

**3.3 Crash it**

1. 🌐 Refresh the page and start the crawl from step 2.1 again.
2. 🌐 After about 8 seconds, click **Save checkpoint**.
3. 🟪 T5: kill the server:

```powershell
Stop-Process -Name crawlsync -Force
```

4. 🟩 T2: run the command from step 1.3 again.
5. 🌐 Refresh the page. ✅ The badge says **Idle**.
6. 🌐 Click **Start crawl**, tick **Resume from checkpoint**, and click **Start session**.

✅ It carries on from the checkpoint, so the numbers can start slightly lower than at the crash. It ends with 42 / 38 / 4.

**3.4 Retry only the failed pages** · 🌐 Browser

Click **Start crawl**, make sure **Resume from checkpoint** and **Retry failed URLs on resume** are both ticked, and click **Start session**.

✅ T1 shows only `robots.txt` and the 4 broken links requested again. It ends with 42 / 38 / 4, because those pages really don't exist.

**3.5 Damaged checkpoint**

1. 🟪 T5: damage the file on purpose:

```powershell
Set-Content data\manual\dash\checkpoints\checkpoint.json "broken"
```

2. 🌐 Refresh the page, click **Start crawl**, tick **Resume from checkpoint**, and click **Start session**.

✅ You still get 42 / 38 / 4. T2 says the primary checkpoint is corrupt and that it recovered from the backup.

---

## Part 4: Safety settings

These two are chosen when the server starts, so they can't be switched from the dashboard.

**4.1 Private addresses are blocked.** Press **Ctrl+C** in 🟩 T2, then start the server without `--allow-local`:

```powershell
.\data\manual\crawlsync.exe --serve --port 8081 --dir data\manual\ssrf\pages --checkpoint-dir data\manual\ssrf\checkpoints
```

🌐 Refresh the page and crawl `http://127.0.0.1:9000/`.

✅ Completed 0, Failed 1. **URL explorer** says `SSRF policy blocked`, and T1 receives no request.

**4.2 Ignore `robots.txt`.** Press **Ctrl+C** in 🟩 T2, then run:

```powershell
.\data\manual\crawlsync.exe --serve --allow-local --ignore-robots --port 8081 --dir data\manual\norobots\pages --checkpoint-dir data\manual\norobots\checkpoints
```

🌐 Refresh the page and crawl `http://127.0.0.1:9000/robots-blocked.html` with Max pages `1`.

✅ Completed 1. The same page was blocked in test 2.3 g.

Press **Ctrl+C** in 🟩 T2 when you're done.

---

## Part 5: Distributed crawling

One coordinator (the manager) hands out URLs to two workers. Here they all run on your computer.

**5.1 Slow the test website down** · 🟦 T1. Press **Ctrl+C**, then run:

```powershell
python testsite\server.py --port 9000 --delay 3
```

**5.2 Start the coordinator** · 🟩 T2

```powershell
.\data\manual\crawlsync.exe --mode coordinator --port 8081 --cluster-token test-token-123 --allow-local --lease-ttl 10s --heartbeat-interval 2s --dir data\manual\cluster\pages --checkpoint-dir data\manual\cluster\checkpoints
```

**5.3 Start worker 1** · 🟨 T3

```powershell
.\data\manual\crawlsync.exe --mode worker --coordinator http://127.0.0.1:8081 --worker-id worker-1 --workers 2 --allow-local --cluster-token test-token-123
```

**5.4 Start worker 2** · 🟧 T4

```powershell
.\data\manual\crawlsync.exe --mode worker --coordinator http://127.0.0.1:8081 --worker-id worker-2 --workers 2 --allow-local --cluster-token test-token-123
```

🌐 Refresh the page. ✅ The badge says **Coordinator**, and the **Cluster** panel lists both workers as **Online**.

**5.5 The controls need the token** · 🌐 Browser

1. Click **Start crawl** and enter: Seed URL `http://127.0.0.1:9000/`, Max pages `100`, Max depth `6`, Domain delay `1000`.
2. Click **Start session**. ✅ A message says the server needs the cluster token.
3. Click **Cancel**, open **API settings**, enter `test-token-123` under **Cluster token**, and click **Save settings**.
4. Click **Start crawl** again. Your values are still there, so click **Start session**. ✅ It runs.

In the **Cluster** panel, both workers get **Active leases**, and the **Websites** table shows the spacing, the next request and the queue.

**5.6 Crash a worker mid-crawl.** When worker-1 shows at least 1 active lease, run this in 🟪 T5:

```powershell
Get-CimInstance Win32_Process -Filter "Name='crawlsync.exe'" | Where-Object CommandLine -like '*worker-1*' | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
```

Right away, run the step 5.3 command again in 🟨 T3.

✅ Within about 15 seconds, **Reclaimed leases** goes up: the lost URLs went back in the queue. The crawl keeps going.

**5.7 Restart the coordinator mid-crawl**

1. 🟩 T2: press **Ctrl+C** while the crawl is still running, then run the step 5.2 command again. Leave the workers alone.
2. 🌐 Refresh the page. ✅ Both workers come back as **Online** by themselves.
3. 🌐 Click **Start crawl**, tick **Resume from checkpoint**, and click **Start session**.

✅ It carries on and ends with 42 / 38 / 4.

If the crawl had already finished in step 1, start a new one and try again.

---

## Part 6: Clean up

1. Press **Ctrl+C** in 🟨 T3, 🟧 T4, 🟩 T2 and 🟦 T1.
2. Delete the test output · 🟪 T5

```powershell
Remove-Item -Recurse -Force data\manual
```

---

## Optional: automated tests

This runs every automated check by itself in about 2 minutes · 🟩 T2

```powershell
powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors
```

✅ Prints `ALL MOCK-SITE & DISTRIBUTED E2E CHECKS PASSED.` A long `ConnectionResetError` message during step `5b/5` is normal: the test kills a worker on purpose. It is harmless if the line above still appears at the end.

## If something goes wrong

| Problem | Fix |
| :--- | :--- |
| Port 8081 is taken by another program | Pick another number, such as `8090`, and use it everywhere this guide says `8081`. |
| `address already in use` | An earlier run is still open. Run `Stop-Process -Name crawlsync -Force`, or press Ctrl+C in T1 for the test website. |
| Everything fails with 0 completed | Check that T1 is running and that the server was started with `--allow-local`. |
| `An unexpected internal error occurred` when resuming | There is no checkpoint yet. Untick **Resume from checkpoint** and start a normal crawl first. |
| A crawl does something unexpected | Refresh the page. **Resume from checkpoint** may still be ticked from last time. |
| The dashboard says the server needs the cluster token | Enter it again in **API settings**. It is forgotten when you close the tab. |
| Windows Firewall asks for permission | Local tests work even if you decline. Allow it only for workers on other computers. |
