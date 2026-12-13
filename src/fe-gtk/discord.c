/* HexCord's GTK frontend for the Discordo transport. GPL-2.0-or-later. */
#include "config.h"
#include <string.h>
#ifdef WIN32
#include <windows.h>
#include <wincred.h>
#else
#include <libsecret/secret.h>
#endif
#include "../common/hexchat.h"
#include "../common/hexchatc.h"
#include "../common/cfgfiles.h"
#include "../common/server.h"
#include "../common/fe.h"
#include "../common/text.h"
#include "../common/util.h"
#include "fe-gtk.h"
#include "maingui.h"
#include "palette.h"
#include "menu.h"
#include "discord.h"
#include "chanview.h"

#define STATUS_ID G_MAXUINT64
#define DM_ID (STATUS_ID - 1)

/* All session and widget access stays on the GTK thread. Each asynchronous
 * operation holds its own stream reference, so a reconnect cannot consume a
 * pending read or write from the previous account. */
static GSubprocess *process;
static GDataInputStream *input;
static GOutputStream *output;
static GQueue writes = G_QUEUE_INIT;
static gboolean writing;
static GHashTable *guilds, *channels;
static char username[NICKLEN];
static gboolean clearing;
static guint member_timeout;

static void
cancel_member_timeout (void)
{
	if (member_timeout)
		g_source_remove (member_timeout);
	member_timeout = 0;
}

static void
release_line (char *line)
{
	volatile char *p = line;
	while (*p)
		*p++ = 0;
	g_free (line);
}

static char *pending_key;
static gboolean startup_pending;

#ifdef WIN32
static wchar_t *
credential_target (void)
{
	char *name = g_strconcat ("HexCord/Discord/", get_xdir (), NULL);
	wchar_t *target = g_utf8_to_utf16 (name, -1, NULL, NULL, NULL);
	g_free (name);
	return target;
}
#else
static const SecretSchema schema = {
	.name = "io.github.HexCord.Discord",
	.attributes = {{"profile", SECRET_SCHEMA_ATTRIBUTE_STRING}, {NULL, 0}}
};
#endif

/* Each config directory has its own entry in the OS password store. */
static gboolean
save_key (const char *key)
{
	gboolean ok;
#ifdef WIN32
	wchar_t *target = credential_target ();
	if (!target)
		return FALSE;
	if (key)
	{
		CREDENTIALW cred = {0};
		cred.Type = CRED_TYPE_GENERIC;
		cred.TargetName = target;
		cred.UserName = L"HexCord Discord";
		cred.CredentialBlob = (LPBYTE)key;
		cred.CredentialBlobSize = strlen (key);
		cred.Persist = CRED_PERSIST_LOCAL_MACHINE;
		ok = CredWriteW (&cred, 0);
	}
	else
		ok = CredDeleteW (target, CRED_TYPE_GENERIC, 0) || GetLastError () == ERROR_NOT_FOUND;
	g_free (target);
#else
	GError *error = NULL;
	if (key)
		ok = secret_password_store_sync (&schema, SECRET_COLLECTION_DEFAULT, "HexCord Discord",
		                                 key, NULL, &error, "profile", get_xdir (), NULL);
	else
	{
		secret_password_clear_sync (&schema, NULL, &error, "profile", get_xdir (), NULL);
		ok = error == NULL;
	}
	g_clear_error (&error);
#endif
	if (!ok)
	{
		fe_message (key ? _("Unable to save the Discord key. Check your password store.") :
		                  _("Unable to remove the Discord key. Check your password store."), FE_MSG_ERROR);
		return FALSE;
	}
	prefs.hex_discord_auto = key != NULL;
	if (!save_config ())
		fe_message (_("Could not save the Discord startup preference."), FE_MSG_ERROR);
	return TRUE;
}

void
discord_stop (void)
{
	cancel_member_timeout ();
	startup_pending = FALSE;
	g_clear_pointer (&pending_key, release_line);
	if (process)
		g_subprocess_force_exit (process);
	g_clear_object (&process);
	g_clear_object (&input);
	g_clear_object (&output);
	while (!g_queue_is_empty (&writes))
		release_line (g_queue_pop_head (&writes));
	writing = FALSE;
}

static void write_next (void);

static void
write_done (GObject *stream, GAsyncResult *result, gpointer line)
{
	gboolean ok = g_output_stream_write_all_finish (G_OUTPUT_STREAM (stream), result, NULL, NULL);
	release_line (line);
	if (stream != G_OBJECT (output))
		return;
	writing = FALSE;
	if (ok)
		write_next ();
	else
	{
		discord_stop ();
		fe_message (_("Lost the connection to the Discord helper."), FE_MSG_ERROR);
	}
}

static void
write_next (void)
{
	char *line;
	if (writing || g_queue_is_empty (&writes))
		return;
	line = g_queue_pop_head (&writes);
	writing = TRUE;
	g_output_stream_write_all_async (output, line, strlen (line), G_PRIORITY_DEFAULT,
	                                 NULL, write_done, line);
}

static void
enqueue (char *line)
{
	g_queue_push_tail (&writes, line);
	write_next ();
}

static void
discord_send (session *sess, const char *text)
{
	if (!output)
		PrintText (sess, _("Disconnected. Open HexCord → Discord to reconnect."));
	else if (!sess->discord_channel)
		PrintText (sess, _("Select a Discord channel in the tree to send messages."));
	else if (strpbrk (text, "\r\n") || g_utf8_strlen (text, -1) > 2000)
		PrintText (sess, _("Message not sent. Use a single line of up to 2,000 characters."));
	else
		enqueue (g_strdup_printf ("send\t%" G_GUINT64_FORMAT "\t%s\n", sess->discord_channel, text));
}

/* Keep the Discord list separate from IRC nick actions and mode buttons. */
static gboolean
members_unavailable (gpointer data)
{
	member_timeout = 0;
	if (current_tab && current_tab->discord_channel && current_tab->gui->discord_count)
		gtk_label_set_text (GTK_LABEL (current_tab->gui->discord_count), _("Members unavailable"));
	return FALSE;
}

static void
request_page (session *sess, guint page)
{
	session_gui *gui = sess->gui;
	GtkTreeModel *model = gtk_tree_view_get_model (GTK_TREE_VIEW (gui->discord_names));
	cancel_member_timeout ();
	gui->discord_page = page;
	gtk_widget_set_visible (gtk_widget_get_parent (gui->discord_next), page > 0);
	gtk_list_store_clear (GTK_LIST_STORE (model));
	gtk_label_set_text (GTK_LABEL (gui->discord_count), output ? _("Loading members…") : _("Disconnected"));
	gtk_widget_set_sensitive (gui->discord_prev, page > 0);
	gtk_widget_set_sensitive (gui->discord_next, FALSE);
	if (output && !clearing)
	{
		member_timeout = g_timeout_add_seconds (12, members_unavailable, NULL);
		enqueue (g_strdup_printf ("members\t%" G_GUINT64_FORMAT "\t%u\n", sess->discord_channel, page));
	}
}

static void
change_page (GtkWidget *button, session_gui *gui)
{
	if (current_tab && current_tab->gui == gui && current_tab->discord_channel)
		request_page (current_tab, gui->discord_page + (button == gui->discord_next ? 1 : -1));
}

static void
create_members (session_gui *gui)
{
	GtkWidget *box, *scroll, *bar, *tree;
	GtkListStore *store;
	GtkCellRenderer *renderer;

	gui->discord_members = box = gtk_vbox_new (FALSE, 3);
	gtk_box_pack_start (GTK_BOX (gui->user_box), box, TRUE, TRUE, 0);
	gui->discord_count = gtk_label_new (NULL);
	gtk_label_set_ellipsize (GTK_LABEL (gui->discord_count), PANGO_ELLIPSIZE_END);
	gtk_box_pack_start (GTK_BOX (box), gui->discord_count, FALSE, FALSE, 2);
	scroll = gtk_scrolled_window_new (NULL, NULL);
	gtk_scrolled_window_set_policy (GTK_SCROLLED_WINDOW (scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
	gtk_box_pack_start (GTK_BOX (box), scroll, TRUE, TRUE, 0);
	store = gtk_list_store_new (2, G_TYPE_STRING, G_TYPE_STRING);
	gui->discord_names = tree = gtk_tree_view_new_with_model (GTK_TREE_MODEL (store));
	g_object_unref (store);
	gtk_tree_view_set_headers_visible (GTK_TREE_VIEW (tree), FALSE);
	gtk_tree_view_set_tooltip_column (GTK_TREE_VIEW (tree), 1);
	renderer = gtk_cell_renderer_text_new ();
	g_object_set (renderer, "ellipsize", PANGO_ELLIPSIZE_END, NULL);
	gtk_tree_view_insert_column_with_attributes (GTK_TREE_VIEW (tree), -1, "", renderer, "text", 0, NULL);
	if (prefs.hex_gui_ulist_style)
	{
		gtk_widget_set_style (tree, input_style);
		gtk_widget_modify_base (tree, GTK_STATE_NORMAL, &colors[COL_BG]);
	}
	gtk_container_add (GTK_CONTAINER (scroll), tree);
	bar = gtk_hbox_new (TRUE, 2);
	gtk_box_pack_start (GTK_BOX (box), bar, FALSE, FALSE, 0);
	gui->discord_prev = gtk_button_new_with_label ("‹");
	gui->discord_next = gtk_button_new_with_label ("›");
	gtk_widget_set_tooltip_text (gui->discord_prev, _("Previous members"));
	gtk_widget_set_tooltip_text (gui->discord_next, _("More members"));
	gtk_box_pack_start (GTK_BOX (bar), gui->discord_prev, TRUE, TRUE, 0);
	gtk_box_pack_start (GTK_BOX (bar), gui->discord_next, TRUE, TRUE, 0);
	g_signal_connect (gui->discord_prev, "clicked", G_CALLBACK (change_page), gui);
	g_signal_connect (gui->discord_next, "clicked", G_CALLBACK (change_page), gui);
	gtk_widget_show_all (box);
}

static void
show_members (session *sess, char **f, guint n)
{
	session_gui *gui = sess->gui;
	GtkListStore *store;
	GtkTreeIter iter;
	guint i;
	gboolean more, valid;
	char *heading;
	if (sess != current_tab || !gui->discord_members || gui->discord_page != g_ascii_strtoull (f[2], NULL, 10))
		return;
	cancel_member_timeout ();
	store = GTK_LIST_STORE (gtk_tree_view_get_model (GTK_TREE_VIEW (gui->discord_names)));
	more = !strcmp (f[4], "true");
	heading = !strcmp (f[4], "unavailable") ? g_strdup (_("Members unavailable")) :
	          g_strdup_printf (_("Members (%s)"), f[3]);
	gtk_label_set_text (GTK_LABEL (gui->discord_count), heading);
	g_free (heading);
	gtk_widget_set_sensitive (gui->discord_next, more);
	gtk_widget_set_visible (gtk_widget_get_parent (gui->discord_next), more || gui->discord_page);
	valid = gtk_tree_model_get_iter_first (GTK_TREE_MODEL (store), &iter);
	for (i = 5; i + 2 < n; i += 3)
	{
		const char *status = f[i+2];
		char *label = g_strdup_printf ("%s  %s", !*status || !strcmp (status, "offline") ? "○" : "●", f[i]);
		char *tip = g_markup_escape_text (f[i+1], -1);
		if (!valid)
			gtk_list_store_append (store, &iter);
		gtk_list_store_set (store, &iter, 0, label, 1, tip, -1);
		g_free (label);
		g_free (tip);
		valid = gtk_tree_model_iter_next (GTK_TREE_MODEL (store), &iter);
	}
	while (valid)
		valid = gtk_list_store_remove (store, &iter);
}

void
discord_focus (session *sess)
{
	if (sess->discord_channel)
	{
		if (!sess->gui->discord_members)
			create_members (sess->gui);
		request_page (sess, 0);
	}
	if (output && !clearing && sess->discord_channel && !sess->discord_loaded)
	{
		sess->discord_loaded = TRUE;
		enqueue (g_strdup_printf ("open\t%" G_GUINT64_FORMAT "\n", sess->discord_channel));
	}
}

void
discord_closed (session *sess)
{
	if (sess->discord_channel)
	{
		if (output && sess->discord_loaded)
			enqueue (g_strdup_printf ("close\t%" G_GUINT64_FORMAT "\n", sess->discord_channel));
		g_hash_table_remove (channels, &sess->discord_channel);
	}
	else if (sess->type == SESS_SERVER)
		g_hash_table_remove (guilds, &sess->server->discord_guild);
	if (!g_hash_table_size (guilds) && !clearing)
		discord_stop ();
}

static void
rename_tab (session *sess, const char *name)
{
	if (strcmp (sess->channel, name))
	{
		safe_strcpy (sess->channel, name, sizeof sess->channel);
		fe_set_channel (sess);
		fe_set_title (sess);
	}
}

/* The status session owns the entire Discord branch. Guilds still have
 * separate server objects for routing, topics and message history. */
session *
discord_parent (session *sess)
{
	guint64 status_id = STATUS_ID;
	if (sess->server->discord_guild == STATUS_ID)
		return NULL;
	if (sess->type == SESS_SERVER)
		return g_hash_table_lookup (guilds, &status_id);
	return sess->server->server_session;
}

static session *
guild_tab (guint64 id, const char *name)
{
	session *sess = g_hash_table_lookup (guilds, &id);
	char *label = (id == STATUS_ID || id == DM_ID) ? g_strdup (name) : g_strdup_printf ("◆ %s", name);
	if (!sess)
	{
		server *serv = server_new ();
		serv->discord_guild = id;
		serv->discord_send = discord_send;
		safe_strcpy (serv->nick, username, sizeof serv->nick);
		safe_strcpy (serv->servername, name, sizeof serv->servername);
		sess = new_discord_session (serv, label, SESS_SERVER, id == STATUS_ID);
		g_hash_table_insert (guilds, &serv->discord_guild, sess);
	}
	else
	{
		safe_strcpy (sess->server->servername, name, sizeof sess->server->servername);
		rename_tab (sess, label);
	}
	sess->discord_seen = TRUE;
	g_free (label);
	return sess;
}

static void
channel_tab (session *parent, guint64 id, char *name, char *topic)
{
	session *sess = g_hash_table_lookup (channels, &id);
	if (!sess)
	{
		sess = new_discord_session (parent->server, name, SESS_CHANNEL, FALSE);
		sess->discord_channel = id;
		g_hash_table_insert (channels, &sess->discord_channel, sess);
	}
	else
	{
		rename_tab (sess, name);
		chan_discord_update (parent->res->tab, sess->res->tab);
	}
	sess->discord_seen = TRUE;
	if (!*topic)
		topic = name;
	if (g_strcmp0 (topic, sess->topic))
	{
		g_free (sess->topic);
		sess->topic = g_strdup (topic);
		fe_set_topic (sess, topic, topic);
	}
}

/* HexChat prepends sessions, so each guild's children precede their parent.
 * Close children first to avoid its interactive close-all prompt. */
static void
close_tabs (guint64 id, gboolean stale_only)
{
	GSList *link, *next;
	clearing = TRUE;
	for (link = sess_list; link; link = next)
	{
		session *sess = link->data;
		guint64 guild = sess->server->discord_guild;
		next = link->next;
		if (guild && (!id || id == guild) && (!stale_only || !sess->discord_seen))
			fe_close_window (sess);
	}
	clearing = FALSE;
}

void
discord_disconnect (void)
{
	GSList *it;
	discord_stop ();
	for (it = sess_list; it; it = it->next)
		if (!((session *)it->data)->server->discord_guild)
			break;
	/* Keep a window open for the next connection. */
	if (!it && sess_list)
		new_ircwindow (NULL, NULL, SESS_SERVER, TRUE);
	close_tabs (0, FALSE);
}

static void
clear_seen (GHashTable *table, server *serv)
{
	GHashTableIter iter;
	gpointer value;
	g_hash_table_iter_init (&iter, table);
	while (g_hash_table_iter_next (&iter, NULL, &value))
	{
		session *sess = value;
		if ((!serv || sess->server == serv) && sess->server->discord_guild != STATUS_ID)
			sess->discord_seen = FALSE;
	}
}

static void
event (char **f, guint n)
{
	guint64 id, status_id = STATUS_ID;
	session *parent, *sess, *status;
	if (n < 2)
		return;
	id = !strcmp (f[1], "dm") ? DM_ID : g_ascii_strtoull (f[1], NULL, 10);
	status = g_hash_table_lookup (guilds, &status_id);
	if (!strcmp (f[0], "error"))
	{
		discord_stop ();
		if (status)
			PrintText (status, f[1]);
		fe_message (f[1], FE_MSG_ERROR);
	}
	else if (!strcmp (f[0], "warning") && status)
		PrintText (status, f[1]);
	else if (!strcmp (f[0], "ready"))
	{
		if (pending_key)
		{
			save_key (pending_key);
			g_clear_pointer (&pending_key, release_line);
		}
		safe_strcpy (username, f[1], sizeof username);
		clear_seen (guilds, NULL);
		if (status)
			PrintTextf (status, _("Connected as %s. Loading Discord servers…"), username);
	}
	else if (!strcmp (f[0], "synced"))
	{
		GList *items = g_hash_table_get_values (guilds), *l;
		for (l = items; l; l = l->next)
		{
			sess = l->data;
			if (!sess->discord_seen)
				close_tabs (sess->server->discord_guild, FALSE);
		}
		g_list_free (items);
		if (status)
			PrintTextf (status, _("Loaded %s Discord servers. Expand a server to choose a channel."), f[1]);
	}
	else if (id && !strcmp (f[0], "guild") && n == 3)
	{
		parent = guild_tab (id, f[2]);
		if (id == DM_ID && status)
			chan_discord_position (status->res->tab, parent->res->tab, 0);
	}
	else if (!strcmp (f[0], "dmactivity"))
	{
		sess = g_hash_table_lookup (channels, &id);
		if (sess && sess->server->discord_guild == DM_ID)
		{
			parent = sess->server->server_session;
			chan_discord_position (parent->res->tab, sess->res->tab, 0);
			fe_set_tab_color (sess, FE_COLOR_NEW_MSG);
		}
	}
	else if (!strcmp (f[0], "order") && status)
	{
		guint i;
		guint64 dm_id = DM_ID;
		int position = g_hash_table_contains (guilds, &dm_id) ? 1 : 0;
		for (i = 1; i < n; i++)
		{
			id = g_ascii_strtoull (f[i], NULL, 10);
			sess = g_hash_table_lookup (guilds, &id);
			if (sess && sess != status)
				chan_discord_position (status->res->tab, sess->res->tab, position++);
		}
	}
	else if (!strcmp (f[0], "members") && n >= 5)
	{
		sess = g_hash_table_lookup (channels, &id);
		if (sess)
			show_members (sess, f, n);
	}
	else if (strcmp (f[0], "message") && strcmp (f[0], "notice") && strcmp (f[0], "failed") &&
	         (parent = g_hash_table_lookup (guilds, &id)))
	{
		if (!strcmp (f[0], "begin"))
		{
			clear_seen (channels, parent->server);
			chan_discord_begin (parent->res->tab);
		}
		else if (!strcmp (f[0], "category") && n == 4)
			chan_discord_category (parent->res->tab, g_ascii_strtoull (f[2], NULL, 10), f[3]);
		else if (!strcmp (f[0], "channel") && n == 5)
			channel_tab (parent, g_ascii_strtoull (f[2], NULL, 10), f[3], f[4]);
		else if (!strcmp (f[0], "end") && n == 3)
		{
			chan_discord_end (parent->res->tab);
			close_tabs (id, TRUE);
			if (!parent->discord_loaded)
			{
				if (id == DM_ID)
					PrintTextf (parent, _("%s private conversations. Select one to load its history."), f[2]);
				else
					PrintTextf (parent, _("%s — %s visible channels"), parent->server->servername, f[2]);
				parent->discord_loaded = TRUE;
			}
		}
		else if (!strcmp (f[0], "restricted") && n == 3)
			PrintText (parent, f[2]);
		else if (!strcmp (f[0], "remove"))
			close_tabs (id, FALSE);
	}
	else if ((sess = g_hash_table_lookup (channels, &id)))
	{
		if (!strcmp (f[0], "message") && n == 5)
		{
			time_t stamp = (time_t)g_ascii_strtoll (f[2], NULL, 10);
			if (prefs.hex_text_color_nicks)
				PrintTextTimeStampf (sess, stamp, "\003%02d%s\017\t%s", text_color_of (f[3]), f[3], f[4]);
			else
				PrintTextTimeStampf (sess, stamp, "%s\t%s", f[3], f[4]);
			fe_set_tab_color (sess, FE_COLOR_NEW_MSG);
		}
		else if (n == 3)
		{
			if (!strcmp (f[0], "failed"))
				sess->discord_loaded = FALSE;
			PrintText (sess, f[2]);
		}
	}
}

static void
read_done (GObject *stream, GAsyncResult *result, gpointer data)
{
	char *line = g_data_input_stream_read_line_finish_utf8 (G_DATA_INPUT_STREAM (stream), result, NULL, NULL);
	if (stream == G_OBJECT (input))
	{
		if (line)
		{
			char **fields = g_strsplit (line, "\t", -1);
			event (fields, g_strv_length (fields));
			g_strfreev (fields);
			if (stream == G_OBJECT (input))
				g_data_input_stream_read_line_async (input, G_PRIORITY_DEFAULT, NULL, read_done, NULL);
		}
		else
		{
			discord_stop ();
			fe_message (_("Discord disconnected. Open HexCord → Discord to reconnect."), FE_MSG_ERROR);
		}
	}
	g_free (line);
}

static gboolean
connect_account (const char *authorization)
{
	char *dir, *helper;
	GSubprocess *child;
	GError *error = NULL;
	session *status;
#ifdef WIN32
	wchar_t file[32768];
	DWORD len = GetModuleFileNameW (NULL, file, G_N_ELEMENTS (file));
	char *exe = len && len < G_N_ELEMENTS (file) ? g_utf16_to_utf8 (file, len, NULL, NULL, NULL) : NULL;
#else
	char *exe = g_file_read_link ("/proc/self/exe", NULL);
#endif
	if (!exe)
	{
		fe_message (_("Cannot locate the HexCord executable."), FE_MSG_ERROR);
		return FALSE;
	}
	dir = g_path_get_dirname (exe);
	g_free (exe);
#ifdef WIN32
	helper = g_build_filename (dir, "hexcord-discord.exe", NULL);
#else
	helper = g_build_filename (dir, "hexcord-discord", NULL);
#endif
	g_free (dir);
	child = g_subprocess_new (G_SUBPROCESS_FLAGS_STDIN_PIPE | G_SUBPROCESS_FLAGS_STDOUT_PIPE,
	                          &error, helper, NULL);
	g_free (helper);
	if (!child)
	{
		fe_message (error->message, FE_MSG_ERROR);
		g_error_free (error);
		return FALSE;
	}
	if (!guilds)
	{
		guilds = g_hash_table_new (g_int64_hash, g_int64_equal);
		channels = g_hash_table_new (g_int64_hash, g_int64_equal);
	}
	else
		discord_disconnect ();

	process = child;
	input = g_data_input_stream_new (g_subprocess_get_stdout_pipe (child));
	output = g_object_ref (g_subprocess_get_stdin_pipe (child));
	/* A hidden switcher would leave all the incoming channels inaccessible. */
	if (prefs.hex_gui_tab_layout != 2 || prefs.hex_gui_tab_pos == 7)
	{
		prefs.hex_gui_tab_layout = 2;
		prefs.hex_gui_tab_pos = 1;
		menu_change_layout ();
	}
	strcpy (username, "Discord");
	status = guild_tab (STATUS_ID, "Discord");
	PrintText (status, _("Connecting to Discord…"));
	enqueue (g_strconcat (authorization, "\n", NULL));
	g_data_input_stream_read_line_async (input, G_PRIORITY_DEFAULT, NULL, read_done, NULL);
	return TRUE;
}

static void
startup_key (const char *key)
{
	if (!startup_pending || process || hexchat_is_quitting)
		return;
	startup_pending = FALSE;
	if (key && *key && !strpbrk (key, "\r\n\t"))
		connect_account (key);
	else
		fe_message (_("Unable to read the saved Discord key. Open HexCord → Discord to reconnect."), FE_MSG_ERROR);
}

#ifndef WIN32
static void
key_loaded (GObject *source, GAsyncResult *result, gpointer data)
{
	char *key = secret_password_lookup_finish (result, NULL);
	startup_key (key);
	if (key)
		secret_password_free (key);
}
#endif

void
discord_startup (void)
{
	startup_pending = TRUE;
#ifdef WIN32
	wchar_t *target = credential_target ();
	PCREDENTIALW cred;
	char *key = NULL;
	if (target && CredReadW (target, CRED_TYPE_GENERIC, 0, &cred))
	{
		if (cred->CredentialBlobSize)
			key = g_strndup ((char *)cred->CredentialBlob, cred->CredentialBlobSize);
		CredFree (cred);
	}
	g_free (target);
	startup_key (key);
	g_clear_pointer (&key, release_line);
#else
	secret_password_lookup (&schema, NULL, key_loaded, NULL, "profile", get_xdir (), NULL);
#endif
}

static void
token_changed (GtkEntry *entry, GtkDialog *dialog)
{
	const char *s = gtk_entry_get_text (entry);
	gtk_dialog_set_response_sensitive (dialog, GTK_RESPONSE_OK, *s && !strpbrk (s, "\r\n\t"));
}

gboolean
discord_dialog (GtkWindow *parent)
{
	GtkWidget *dialog, *box, *entry, *label, *remember;
	int response;
	gboolean connected = FALSE;
	startup_pending = FALSE;
	dialog = gtk_dialog_new_with_buttons (_("Discord — HexCord"), parent,
	           GTK_DIALOG_MODAL | GTK_DIALOG_DESTROY_WITH_PARENT, GTK_STOCK_CANCEL,
	           GTK_RESPONSE_CANCEL, process ? _("_Reconnect") : _("_Connect"), GTK_RESPONSE_OK, NULL);
	if (guilds && g_hash_table_size (guilds))
		gtk_dialog_add_button (GTK_DIALOG (dialog), _("_Disconnect"), GTK_RESPONSE_REJECT);
	if (prefs.hex_discord_auto)
		gtk_dialog_add_button (GTK_DIALOG (dialog), _("_Forget Key"), GTK_RESPONSE_APPLY);
	gtk_dialog_set_default_response (GTK_DIALOG (dialog), GTK_RESPONSE_OK);
	gtk_window_set_resizable (GTK_WINDOW (dialog), FALSE);
	gtk_container_set_border_width (GTK_CONTAINER (dialog), 10);
	box = gtk_vbox_new (FALSE, 9);
	gtk_box_pack_start (GTK_BOX (gtk_dialog_get_content_area (GTK_DIALOG (dialog))), box, FALSE, FALSE, 0);
	gtk_container_set_border_width (GTK_CONTAINER (box), 6);
	label = gtk_label_new (NULL);
	gtk_label_set_markup (GTK_LABEL (label), _("<b>Discord Authorization</b>"));
	gtk_misc_set_alignment (GTK_MISC (label), 0, 0.5);
	gtk_box_pack_start (GTK_BOX (box), label, FALSE, FALSE, 0);
	entry = gtk_entry_new ();
	gtk_label_set_mnemonic_widget (GTK_LABEL (label), entry);
	gtk_entry_set_visibility (GTK_ENTRY (entry), FALSE);
	gtk_entry_set_max_length (GTK_ENTRY (entry), 4096);
	gtk_entry_set_activates_default (GTK_ENTRY (entry), TRUE);
	gtk_entry_set_width_chars (GTK_ENTRY (entry), 48);
	gtk_box_pack_start (GTK_BOX (box), entry, FALSE, FALSE, 0);
	remember = gtk_check_button_new_with_mnemonic (_("_Remember key and connect on startup"));
	gtk_toggle_button_set_active (GTK_TOGGLE_BUTTON (remember), prefs.hex_discord_auto);
	gtk_box_pack_start (GTK_BOX (box), remember, FALSE, FALSE, 0);
	label = gtk_label_new (_("Paste the raw token or the full Authorization header.\n"
	                          "Use “Bearer ” only for OAuth2. Saved keys are kept\n"
	                          "in your system password store.\n\n"
	                          "Discord may suspend accounts using unofficial clients."));
	gtk_misc_set_alignment (GTK_MISC (label), 0, 0.5);
	gtk_box_pack_start (GTK_BOX (box), label, FALSE, FALSE, 0);
	g_signal_connect (entry, "changed", G_CALLBACK (token_changed), dialog);
	token_changed (GTK_ENTRY (entry), GTK_DIALOG (dialog));
	gtk_widget_show_all (dialog);
	gtk_widget_grab_focus (entry);
	response = gtk_dialog_run (GTK_DIALOG (dialog));
	if (response == GTK_RESPONSE_OK)
	{
		const char *key = gtk_entry_get_text (GTK_ENTRY (entry));
		connected = connect_account (key);
		if (connected && gtk_toggle_button_get_active (GTK_TOGGLE_BUTTON (remember)))
			pending_key = g_strdup (key);
		else if (connected && prefs.hex_discord_auto)
			save_key (NULL);
	}
	else if (response == GTK_RESPONSE_APPLY)
	{
		g_clear_pointer (&pending_key, release_line);
		save_key (NULL);
	}
	else if (response == GTK_RESPONSE_REJECT)
		discord_disconnect ();
	gtk_entry_set_text (GTK_ENTRY (entry), "");
	gtk_widget_destroy (dialog);
	return connected;
}
