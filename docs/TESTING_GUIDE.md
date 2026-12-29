# CrawlSync Manual Testing Guide

Copy-paste commands to try every feature by hand, in order. Commands are for **Windows PowerShell**. The whole guide takes about 30 minutes.

## Which terminal is which

Open five PowerShell windows, or five tabs in Windows Terminal. Each step says where to run its command.

| Marker | Used for |
| :--- | :--- |
| 🟦 **T1** | The test website. Leave it running. |
| 🟩 **T2** | The crawler, and later the coordinator |
| 🟨 **T3** | Worker 1 |
| 🟧 **T4** | Worker 2 |
| 🟪 **T5** | Quick checks and killing processes |
| 🌐 **Browser** | The test website and the dashboard |

Run this first in **every** terminal, with your own folder path:

```powershell
cd "D:\College\Sem 5\CrawlSync"
```

All test output goes to `data\manual\`, which Git ignores. Your normal `data\pages` and `data\checkpoints` folders are not touched.

---

## Part 0: Set up

**0.1 Check the tools** · 🟩 T2

```powershell
go version
python --version
```

**0.2 Build the program** · 🟩 T2

```powershell
go build -o data\manual\crawlsync.exe .\cmd\crawlsync
```

✅ No output means it worked. Build again whenever the code changes.

**0.3 Run the automated tests** · 🟩 T2

```powershell
powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors
```

✅ Ends without errors. The mock-site part prints `ALL MOCK-SITE & DISTRIBUTED E2E CHECKS PASSED.`

---

## Part 1: Start the test website

**1.1 Start it** · 🟦 T1

```powershell
python testsite\server.py --port 9000 --delay 1
```

✅ Shows `Server URL: http://127.0.0.1:9000/`. Every page takes 1 second on purpose, like a slow website. T1 prints each request it receives.

**1.2 Look at it** · 🌐 Browser

- `http://127.0.0.1:9000/` is the home page.
- `http://127.0.0.1:9000/robots.txt` shows that `/robots-blocked.html` is off limits to crawlers.

---

## Part 2: Command-line crawling

Run all of these in 🟩 **T2**. Each one ends with a summary to compare.

**2.1 Crawl the whole site**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --allow-local --workers 4 --max-pages 100 --max-depth 6 --dir data\manual\full\pages --checkpoint-dir data\manual\full\checkpoints
```

✅ After about 20 seconds: `Discovered: 42`, `Completed: 38`, `Failed: 4`. The 4 failures are broken links placed there on purpose.

**2.2 Check the saved pages**

```powershell
(Get-ChildItem data\manual\full\pages -Recurse -Filter *.html).Count
Get-ChildItem data\manual\full\pages | Select-Object -First 5
```

✅ `38`, stored in folders with two-character names such as `0a` or `f3`.

**2.3 See concurrency: 1 worker, then 8 workers**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --allow-local --workers 1 --domain-delay 0 --max-pages 100 --max-depth 6 --dir data\manual\w1\pages --checkpoint-dir data\manual\w1\checkpoints
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --allow-local --workers 8 --domain-delay 0 --max-pages 100 --max-depth 6 --dir data\manual\w8\pages --checkpoint-dir data\manual\w8\checkpoints
```

✅ Both find 42 URLs, but the second `Total Elapsed` is several times shorter.

**2.4 Limit the depth, then the page count**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --allow-local --max-depth 0 --dir data\manual\depth\pages --checkpoint-dir data\manual\depth\checkpoints
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --allow-local --max-pages 5 --dir data\manual\cap\pages --checkpoint-dir data\manual\cap\checkpoints
```

✅ `Completed: 1` for the first and `Completed: 5` for the second.

**2.5 Duplicate detection**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/fixtures/duplicate-test/index.html --allow-local --dir data\manual\dup\pages --checkpoint-dir data\manual\dup\checkpoints
```

✅ `Completed: 4`. Several pages link to `shared.html`, but 🟦 T1 shows only one request for it.

**2.6 Private address protection (SSRF)**

The same crawl, without `--allow-local`:

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --dir data\manual\ssrf\pages --checkpoint-dir data\manual\ssrf\checkpoints
```

✅ `Completed: 0`, `Failed: 1`, and T1 receives no request.

**2.7 Error pages are not saved**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/status-500 --allow-local --max-retries 0 --dir data\manual\err\pages --checkpoint-dir data\manual\err\checkpoints
```

✅ `Completed: 0`, `Failed: 1`.

**2.8 Obeying `robots.txt`, then ignoring it**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/robots-blocked.html --allow-local --dir data\manual\rob1\pages --checkpoint-dir data\manual\rob1\checkpoints
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/robots-blocked.html --allow-local --ignore-robots --max-pages 1 --dir data\manual\rob2\pages --checkpoint-dir data\manual\rob2\checkpoints
```

✅ First: `Robots Blocked: 1`, `Completed: 0`. Second: `Completed: 1`.

**2.9 Automatic retries**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/flaky-503 --allow-local --max-pages 1 --dir data\manual\r503\pages --checkpoint-dir data\manual\r503\checkpoints
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/rate-limited-429 --allow-local --max-pages 1 --dir data\manual\r429\pages --checkpoint-dir data\manual\r429\checkpoints
```

✅ Both end with `Completed: 1`. T1 shows the page failing (twice for 503, once for 429) before it succeeds.

These two pages fail only the first time. To repeat this step, restart the test website (Ctrl+C in 🟦 T1, then step 1.1).

**2.10 Polite spacing between requests**

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/paced-index.html --allow-local --max-depth 1 --max-pages 5 --domain-delay 2s --dir data\manual\paced\pages --checkpoint-dir data\manual\paced\checkpoints
```

✅ `Completed: 5`. In T1, after a short first burst of up to 3 requests, new ones arrive about 2 seconds apart.

---

## Part 3: Stop, crash and resume

**3.1 Stop halfway** · 🟩 T2. Press **Ctrl+C** after about 6 seconds.

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --allow-local --workers 4 --max-pages 100 --max-depth 6 --dir data\manual\resume\pages --checkpoint-dir data\manual\resume\checkpoints
```

✅ It saves a checkpoint and exits. `Pending` is above 0.

**3.2 Continue** · 🟩 T2

```powershell
.\data\manual\crawlsync.exe --resume --allow-local --dir data\manual\resume\pages --checkpoint-dir data\manual\resume\checkpoints
```

✅ Shows `Recovered Session`, then finishes with 42 / 38 / 4. T1 shows that finished pages were not downloaded again.

**3.3 Retry only the failed pages** · 🟩 T2

```powershell
.\data\manual\crawlsync.exe --resume --retry-failed --allow-local --dir data\manual\resume\pages --checkpoint-dir data\manual\resume\checkpoints
```

✅ T1 shows only `robots.txt` and the 4 broken links requested again. They still fail, because those pages don't exist.

**3.4 Damaged checkpoint** · 🟩 T2

```powershell
Set-Content data\manual\resume\checkpoints\checkpoint.json "broken"
.\data\manual\crawlsync.exe --resume --allow-local --dir data\manual\resume\pages --checkpoint-dir data\manual\resume\checkpoints
```

✅ Says the primary checkpoint is corrupt and recovers from the backup.

**3.5 Real crash.** Start this in 🟩 T2:

```powershell
.\data\manual\crawlsync.exe --url http://127.0.0.1:9000/ --allow-local --workers 4 --max-pages 100 --max-depth 6 --checkpoint-interval 2s --dir data\manual\crash\pages --checkpoint-dir data\manual\crash\checkpoints
```

After about 7 seconds, kill it from 🟪 T5:

```powershell
Stop-Process -Name crawlsync -Force
```

Then resume in 🟩 T2:

```powershell
.\data\manual\crawlsync.exe --resume --allow-local --dir data\manual\crash\pages --checkpoint-dir data\manual\crash\checkpoints
```

✅ Continues from the last automatic checkpoint and finishes with 42 / 38 / 4.

---

## Part 4: Web dashboard

**4.1 Start the server** · 🟩 T2

```powershell
.\data\manual\crawlsync.exe --serve --allow-local --port 8081 --dir data\manual\dash\pages --checkpoint-dir data\manual\dash\checkpoints
```

**4.2 Start a crawl** · 🌐 Browser

1. Open `http://127.0.0.1:8081/`. The badge says **Standalone**.
2. Click **Start crawl** and enter: Seed URL `http://127.0.0.1:9000/`, Max pages `100`, Max depth `6`, Domain delay `1000`.
3. Click **Start session**.

✅ The cards, chart, worker pool and URL list update live.

**4.3 Try the controls while it runs** · 🌐 Browser

| Click | ✅ Expected |
| :--- | :--- |
| **Pause** | Requests already running finish, then the numbers stop changing |
| **Save checkpoint** | A message says the checkpoint was saved |
| **Resume** | The numbers move again |
| **Stop** | After you confirm, the state becomes Stopped |

**4.4 Restart and continue.** Press **Ctrl+C** in 🟩 T2, then run:

```powershell
.\data\manual\crawlsync.exe --serve --allow-local --port 8081 --resume --dir data\manual\dash\pages --checkpoint-dir data\manual\dash\checkpoints
```

Refresh the 🌐 Browser. ✅ The crawl is **Paused** where you left it. Click **Resume** to finish: 42 discovered, 38 completed, 4 failed.

**4.5 Explore the results** · 🌐 Browser

- In **URL explorer**, filter by **Failed**. ✅ Four rows with status 404.
- Change the sort order and page size, and use the page arrows.
- Press **Ctrl+B** to collapse the sidebar.

**4.6 Read the same data from the API** · 🟪 T5

```powershell
Invoke-RestMethod http://127.0.0.1:8081/api/crawl/status | ConvertTo-Json -Depth 5
Invoke-RestMethod http://127.0.0.1:8081/api/crawl/stats | ConvertTo-Json -Depth 5
Invoke-RestMethod "http://127.0.0.1:8081/api/urls?status=failed&limit=5" | ConvertTo-Json -Depth 5
```

Press **Ctrl+C** in 🟩 T2 when you're done.

---

## Part 5: Distributed crawling

One coordinator (the manager) hands out URLs to two workers. Here they all run on your computer.

**5.1 Slow the test website down** · 🟦 T1. Press **Ctrl+C**, then run:

```powershell
python testsite\server.py --port 9000 --delay 3
```

**5.2 It refuses to be open without a token** · 🟩 T2

```powershell
.\data\manual\crawlsync.exe --mode coordinator --host 0.0.0.0 --port 8081
```

✅ `refusing to bind coordinator on non-loopback host without a cluster token`

**5.3 Start the coordinator** · 🟩 T2

```powershell
.\data\manual\crawlsync.exe --mode coordinator --port 8081 --cluster-token test-token-123 --allow-local --lease-ttl 10s --heartbeat-interval 2s --dir data\manual\cluster\pages --checkpoint-dir data\manual\cluster\checkpoints
```

**5.4 A worker with the wrong token is rejected** · 🟨 T3

```powershell
.\data\manual\crawlsync.exe --mode worker --coordinator http://127.0.0.1:8081 --worker-id worker-1 --workers 2 --allow-local --cluster-token wrong
```

✅ Exits with `HTTP 401 (UNAUTHORIZED)`.

**5.5 Start worker 1** · 🟨 T3

```powershell
.\data\manual\crawlsync.exe --mode worker --coordinator http://127.0.0.1:8081 --worker-id worker-1 --workers 2 --allow-local --cluster-token test-token-123
```

**5.6 Start worker 2** · 🟧 T4

```powershell
.\data\manual\crawlsync.exe --mode worker --coordinator http://127.0.0.1:8081 --worker-id worker-2 --workers 2 --allow-local --cluster-token test-token-123
```

✅ Refresh `http://127.0.0.1:8081/` in the 🌐 Browser. The badge says **Coordinator**, and the **Cluster** panel lists both workers as Online.

**5.7 The controls need the token** · 🌐 Browser

1. Click **Start crawl** with the same values as step 4.2. ✅ A message says the server needs the cluster token.
2. Cancel, open **API settings**, enter `test-token-123` under **Cluster token**, and save.
3. Start the crawl again. ✅ It runs, and both workers get work.

In the **Websites** table you can see the time to the next request, the spacing, and the queue.

**5.8 Kill a worker mid-crawl and bring it back.** When worker-1 shows at least 1 **Active lease**, run this in 🟪 T5:

```powershell
Get-CimInstance Win32_Process -Filter "Name='crawlsync.exe'" | Where-Object CommandLine -like '*worker-1*' | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
```

Right away, run the step 5.5 command again in 🟨 T3.

✅ Within about 15 seconds **Reclaimed leases** goes up: the lost URL went back in the queue. The crawl keeps going.

**5.9 Restart the coordinator.** While the crawl is still running, press **Ctrl+C** in 🟩 T2 and leave the workers alone. Then run:

```powershell
.\data\manual\crawlsync.exe --mode coordinator --port 8081 --cluster-token test-token-123 --allow-local --lease-ttl 10s --heartbeat-interval 2s --resume --dir data\manual\cluster\pages --checkpoint-dir data\manual\cluster\checkpoints
```

If the crawl had already finished, start a new one and try again.

✅ Refresh the 🌐 Browser. The crawl is **Paused** and both workers reconnect by themselves. Click **Resume**, and it finishes with 42 / 38 / 4.

**5.10 Try the API without a token** · 🟪 T5

```powershell
Invoke-RestMethod -Method Post http://127.0.0.1:8081/api/crawl/stop -ContentType application/json -Body '{}'
```

✅ An error: `401` Unauthorized.

---

## Part 6: Clean up

1. Press **Ctrl+C** in 🟨 T3, 🟧 T4, 🟩 T2 and 🟦 T1.
2. Delete the test output · 🟪 T5

```powershell
Remove-Item -Recurse -Force data\manual
```

## If something goes wrong

| Problem | Fix |
| :--- | :--- |
| Port 8081 is taken by another program | Pick another number, such as `8090`, and use it everywhere this guide says `8081`. |
| `address already in use` | An earlier run is still open. Run `Stop-Process -Name crawlsync -Force`, or press Ctrl+C in T1 for the test website. |
| Everything fails with 0 completed | Check that T1 is running and that the command has `--allow-local`. |
| Windows Firewall asks for permission | Local tests work even if you decline. Allow it only for workers on other computers. |
| The dashboard looks out of date | Refresh the page after restarting the server. |
