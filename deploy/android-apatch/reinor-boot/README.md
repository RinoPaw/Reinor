# Android boot module

This APatch module starts one previously enrolled ARM64 Agent. It requires
a working APatch BusyBox with flock, a shell-owned data directory, and an
Agent supporting `run`. Build the module from the files in this directory.
Keep the executable, enrollment and local configuration outside Git.

1. Install the verified executable as `reinor-agent` in a private shell-owned
   directory under `/data/local/tmp`. Use this directory for HOME and TMPDIR
   during enrollment. Approve enrollment on your own Gateway first.
2. In the installed module, copy `agent.conf.example` to `agent.conf`. Set
   DEVICE_ID to the approved ID and DATA_DIR to that directory. The shell
   script sources the file as root. Make it root-owned and mode 0600.
3. Use the module Action or reboot. Confirm exactly one device appears
   online. Review `agent.log` locally. Do not publish it with a bug report.

The monitor waits for boot, takes a kernel lock, then starts the Agent with
shell UID and the INET group. Review shell privileges, including any access
to root, before use. The gateway address is read from the saved enrollment.
Missing config disables startup. To stop, create `.stop` in the data
directory, stop the running Agent, and disable the module. Revoke the
enrollment separately if retiring the device.
