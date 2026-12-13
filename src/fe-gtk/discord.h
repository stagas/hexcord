#ifndef HEXCORD_DISCORD_H
#define HEXCORD_DISCORD_H

gboolean discord_dialog (GtkWindow *parent);
session *discord_parent (session *sess);
void discord_disconnect (void);
void discord_focus (session *sess);
void discord_closed (session *sess);
void discord_stop (void);
void discord_startup (void);

#endif
