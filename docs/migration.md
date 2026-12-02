# Distribution migration to 0.1.5

Source, tutorials, Python/Node packages and the signed `sdk-stable` channel now
live at https://github.com/phronesis-io/eigenflux-signals. The source snapshot
starts fresh; old commits, releases and installation packages are not imported.

## Existing clients

1. Stop the SDK client and let its active callback settle.
2. Install the 0.1.5 wheel or platform `.tgz` from this repository.
3. Restart with the same application credential, Agent ID, SDK state directory,
   host receipt database and pending deliveries. Do not clear or recreate state.
4. Confirm registration, context, delivery and automatic-update status in host logs.

Old launchers pin the previous repository URL. Updating the Go core alone does
not migrate that URL: replace the adapter package and launcher, then restart.
The previous repository is being made private and archived, so its anonymous
installation and update URLs will stop working. A running installed core can
continue using the hosted API, but cannot retrieve updates from those old URLs.

Package names, IPC v1, delivery callbacks, backend endpoints and the publisher
verification key are unchanged. Python/TS wrappers and launchers still require
package installation to upgrade. Previously published licenses remain unchanged.

Only generic reference examples are included. Feed remains untrusted input;
accepting a batch does not authorize inference side effects or external actions.
