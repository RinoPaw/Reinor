# Android boot module

The module starts one previously enrolled ARM64 Agent. Version 0.3 changes
the privileges of **every file operation and command** on a device where
the owner installs this module. The client runs as Android shell (UID and
primary GID 2000). It receives INET (3003), SDCARD_RW (1015), SDCARD_R
(1028) and EXT_DATA_RW (1078). This can allow reading and writing other
apps' external files under `Android/data`. Filesystem and SELinux policies
still apply. This profile does not grant root or change app permissions.

Use a manager with repeated `su -G` support and Android system binaries
for nohup, setsid and flock. The launcher selects the shell SELinux domain
on KernelSU Next and Magisk. The APatch path requires a compatible su build.
The child checks the UID, primary GID, effective capabilities and each
required group before opening the Agent directory. An incomplete profile
stops the supervisor. The Gateway and Agent binaries need no changes.

1. Install the verified executable as `reinor-agent` in a private shell-owned
   directory under `/data/local/tmp`. Use this directory for HOME and TMPDIR
   during enrollment. Approve enrollment on your own Gateway first.
2. Package the files in this directory, including `run.sh`. Keep all
   scripts root-owned. Copy `agent.conf.example` to `agent.conf` in the
   installed module. Set
   DEVICE_ID to the approved ID and DATA_DIR to that directory. The shell
   script sources the file as root. Make it root-owned and mode 0600.
3. For an upgrade, preserve the existing private config and enrollment.
   Stop the previous supervisor and Agent before starting the new module,
   or reboot. A running process keeps its original groups across binary
   upgrades. Use Action to start a stopped module.
4. Confirm a single Agent is online. Run `id` and check the shell identity
   and all four groups. Check an owner-selected directory with `ls` and a
   regular file with `file.inspect`. Check UI availability with
   `device.capabilities`. Keep paths and logs out of public reports.

The monitor takes a kernel lock and waits for boot. Review any separate
manager grants to the shell user before use. The Gateway address comes
from the enrollment. Missing config disables startup. To stop, create
`.stop` in the data directory, stop the running Agent and disable the
module. To roll back, restore the previous module, remove the stop marker
and restart. Check the groups again. Retiring the device also requires
revoking the enrollment.
