# Linux Assist: the Stop test's race on a child that is not ours

## What was wrong

`stop_kills_a_running_harness_and_its_group_and_refuses_one_not_yet_started` failed once on main ("its child lives", `linux/tests/assist.rs`, Linux app on archlinux, run 52861020700). `a_timeout_kills_the_whole_process_group` and the GTK Stop and Close checks had the same shape.

The harness's run kills the whole process group and reaps the leader before it returns, so the leader check is safe. The harness's own child (`sleep 3600 &`) is in the group and is killed too, but it is not our child: `kill` returns once the signal is queued, nothing of ours reaps it, and the old `is_gone` (`kill(pid, 0)`, or the state `Z` in `/proc`) ran while it was still dying. A process that is exiting closes its descriptors before it becomes a zombie, so the pipe the run waits on can already be at its end while the process is still not gone.

## The fix (tests only)

`linux/tests/support/pidfd.rs`: a pidfd is opened for each process as soon as its pid is known to be ours (after the stand-in wrote it, before the kill, so a recycled pid cannot stand in for it), and `poll` waits for it to become readable, which happens when the process exits, child or not. The wait is bounded at 10 seconds and its failure is the test's failure ("its child lives"); there is no retry and no sleep. `ESRCH` from `pidfd_open` means the process was already gone. The timeout test, the Rust Stop test and the GTK Stop and Close checks all use it. The timeout stand-in now writes its pids and then a ready file, so the test reads them while the run is still going and watches them before the deadline fires. Where there is no pidfd (a developer's Mac) the same bounded question is asked of the pid.

## Should the product wait for the group to empty?

No. The group kill is certain: SIGKILL cannot be caught or blocked, and `kill(-group)` queues it for every member before it returns. After that the members can do nothing, and the app's own state does not depend on when the kernel finishes tearing them down. The run already waits for the leader to exit, for the pipes to close (a bounded 5 seconds) and removes the working directory before it reports. Waiting for every member to be gone would need a pidfd per member or a poll of the group (which still sees zombies), for no change in what the operator sees. A test is the only place that needs to know the exact moment a process that is not its child is gone.

## Not done

The tests need `pidfd_open` (Linux 5.3 or later) and a container that does not block it; a CI image that did would fail the test loudly with the `pidfd_open` error, not pass.
