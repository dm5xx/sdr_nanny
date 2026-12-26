#include "theme.h"

#include <QApplication>
#include <QPalette>
#include <QStyleHints>

static const Theme colours{"#0f1012", "#000000", "#1a1c20", "#33373f", "#24272d", "#ffffff", "#b0b5bf", "#041a04", "#32cd32", "#5fe05f", "#d4af37",
                           "#32cd32", "#12300f", "#ffb347", "#3a2a10", "#ff6b6b", "#3c2022", "#ffb347", "#4da6ff"};

const Theme &Theme::now() { return colours; }

void Theme::apply() {
    // Also for what Windows draws: title bar and dialogs.
    qApp->styleHints()->setColorScheme(Qt::ColorScheme::Dark);
    const Theme &t = now();
    QPalette p;
    p.setColor(QPalette::Window, t.bg);
    p.setColor(QPalette::Base, t.field);
    p.setColor(QPalette::AlternateBase, t.card);
    p.setColor(QPalette::Button, t.card);
    for (auto r : {QPalette::WindowText, QPalette::Text, QPalette::ButtonText, QPalette::ToolTipText})
        p.setColor(r, t.text);
    p.setColor(QPalette::ToolTipBase, t.card);
    p.setColor(QPalette::PlaceholderText, t.muted);
    p.setColor(QPalette::Highlight, t.accent);
    p.setColor(QPalette::HighlightedText, t.on);
    p.setColor(QPalette::Accent, t.accent);
    qApp->setPalette(p);

    QString s = R"(
* { font-family: "Segoe UI"; font-size: 14px; }
QScrollArea, #page { background: @bg; border: none; }
#header { background: @header; border: none; border-bottom: 2px solid @accent; }
#title { font-size: 25px; font-weight: 600; }
#head { font-size: 16px; font-weight: 600; color: @gold; }
#dial { font-size: 21px; font-weight: 600; }
#small { font-size: 12px; color: @muted; }
#warn { font-size: 12px; color: @warn; }
#error { font-size: 12px; color: @bad; }
#strong { font-weight: 600; }
#letter { background: @line; border-radius: 8px; font-weight: 600; }
#card { background: @card; border: 1px solid @line; border-radius: 10px; }
#rule { background: @line; border: none; max-height: 1px; min-height: 1px; }
#news { background: @card; border: none; border-bottom: 1px solid @line; }
#footer { border: none; border-top: 1px solid @line; background: @bg; }
QPushButton { background: @field; color: @text; border: 2px solid @line; border-radius: 7px; padding: 6px 16px; font-weight: 600; }
QPushButton:hover { border-color: @muted; }
QPushButton:focus { border-color: @text; }
QPushButton#primary { background: @accent; border-color: @accent; color: @on; }
QPushButton#primary:hover { background: @accentHot; border-color: @accentHot; }
QPushButton#primary:focus { border-color: @text; }
QPushButton:disabled, QPushButton#primary:disabled { background: transparent; border-color: @line; color: @muted; }
QPushButton#nav { background: transparent; border: 2px solid transparent; border-radius: 6px; color: @muted; font-size: 15px; font-weight: 400;
  padding: 6px 11px; }
QPushButton#nav:hover { color: @text; background: @field; }
QPushButton#nav:focus { color: @text; text-decoration: underline; }
QPushButton#nav:checked { color: @text; background: @field; border-bottom-color: @warn; }
QPushButton#tab, QPushButton#chip { background: @card; border: 2px solid @card; border-radius: 15px; color: @muted; font-weight: 400; padding: 4px 13px; }
QPushButton#tab:hover, QPushButton#chip:hover { color: @text; }
QPushButton#tab:focus, QPushButton#chip:focus { border-color: @text; }
QPushButton#chip:checked { border-color: @muted; color: @text; }
QPushButton#fold { background: transparent; border: 2px solid transparent; text-align: left; padding: 6px 8px; font-size: 15px; }
QPushButton#fold:hover { background: @field; }
QPushButton#fold:focus { border-color: @text; }
QPushButton#round { padding: 0; font-size: 18px; background: @card; border: 1px solid @line; }
QPushButton#round:hover { border-color: @muted; }
QPushButton#round:focus { border-color: @text; }
QPushButton#tab:checked { background: @accent; border-color: @accent; color: @on; }
QPushButton#tab:checked:focus { border-color: @text; }
QLineEdit, QComboBox { background: @field; color: @text; border: 1px solid @line; border-radius: 7px; padding: 6px 10px; }
QLineEdit:hover, QComboBox:hover { border-color: @muted; }
QLineEdit:focus, QComboBox:focus { border-color: @accent; }
QComboBox QLineEdit { border: none; padding: 0; background: transparent; }
QComboBox::drop-down { border: none; width: 28px; }
QComboBox QAbstractItemView { background: @card; color: @text; border: 1px solid @line; selection-background-color: @accent; selection-color: @on; }
QPlainTextEdit { background: @card; border: 1px solid @line; border-radius: 10px; padding: 8px; font-family: Consolas; font-size: 13px; }
QSlider { min-height: 24px; }
QSlider::groove:horizontal { height: 4px; border-radius: 2px; background: @line; }
QSlider::sub-page:horizontal { height: 4px; border-radius: 2px; background: @accent; }
QSlider::handle:horizontal { width: 16px; height: 16px; margin: -6px 0; border-radius: 8px; background: @accent; }
QSlider::handle:horizontal:hover, QSlider::handle:horizontal:focus { background: @text; }
QScrollBar:vertical { background: transparent; width: 12px; margin: 2px; }
QScrollBar::handle:vertical { background: @line; border-radius: 4px; min-height: 32px; }
QScrollBar::handle:vertical:hover { background: @muted; }
QScrollBar::add-line, QScrollBar::sub-line { height: 0; }
QScrollBar::add-page, QScrollBar::sub-page { background: transparent; }
)";
    // the longer name first: @accent is the start of @accentHot
    const std::pair<const char *, QColor> names[] = {{"@accentHot", t.accentHot}, {"@accent", t.accent}, {"@bg", t.bg}, {"@header", t.header}, {"@gold", t.gold},
        {"@card", t.card}, {"@line", t.line}, {"@field", t.field}, {"@text", t.text}, {"@muted", t.muted}, {"@on", t.on}, {"@warn", t.warn}, {"@bad", t.bad}};
    for (const auto &[name, color] : names)
        s.replace(name, color.name());
    qApp->setStyleSheet(s);
}
