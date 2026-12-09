"""Finder layout for the signed drag-to-install image (loaded by dmgbuild)."""
import os

app = defines['app']
notice = defines['notice']
files = [app, (notice, '.BUILD-NOTICE.txt')]
symlinks = {'Applications': '/Applications'}
background = defines['background']
format = 'UDZO'
filesystem = 'HFS+'
volume_name = 'NYIST Connect'
window_rect = ((180, 120), (720, 440))
icon_locations = {os.path.basename(app): (195, 210), 'Applications': (525, 210)}
icon_size = 112
text_size = 14
show_status_bar = False
show_tab_view = False
show_toolbar = False
show_pathbar = False
show_sidebar = False
arrange_by = None
default_view = 'icon-view'
