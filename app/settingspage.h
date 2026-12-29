// The settings, built from what the engine describes. Nothing here knows a single option by name.
#pragma once
#include <QButtonGroup>
#include <QJsonArray>
#include <QJsonObject>
#include <QPushButton>
#include <QStackedWidget>

#include "widgets.h"

class SettingsPage : public QWidget {
    Q_OBJECT
public:
    SettingsPage();
    void load(const QJsonObject &description); // forgets changes
    QJsonObject changes() const;
    QStringList newTransmitters(const QJsonObject &file) const; // file: its description now, somebody may have edited it; groups whose transmitting is about to be allowed
    void showError(const QString &text);
    void setBusy(bool busy);
    QString get(const QString &key) const { return value[key].toString(); }
    void put(const QString &key, const QString &v); // as if the user had changed the field
    void keep(const QString &key, const QString &v); // is in the file already, without the user's other changes
    QJsonArray groups() const { return about["Groups"].toArray(); }
    void openGroup(const QString &title);
    bool anyDevice() const;
    QWidget *footer; // message and buttons; belongs to all pages that change settings

signals:
    void changed();
    void save();
    void discard();

private:
    enum Kind { Text, Switch, Choice, Serial, Output, Input, Secret }; // settings.Kind
    QWidget *group(const QJsonObject &g);
    QWidget *editor(const QJsonObject &field);
    void set(const QString &key, const QString &value);
    void refresh();
    static bool uses(const QJsonObject &group, const QJsonObject &values); // always, or switched on

    QJsonObject about, saved, value;
    QWidget *tabs;
    QButtonGroup *tabGroup;
    QStackedWidget *pages;
    QLabel *message;
    QPushButton *saveButton, *discardButton;
    QString error, unknown; // unknown: lines of the file that stop the engine
    bool busy = false;
};
