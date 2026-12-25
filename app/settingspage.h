// The settings, built from what the engine describes. Nothing here knows a single option by name.
#pragma once
#include <QButtonGroup>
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
    QStringList newTransmitters() const; // groups whose transmitting is about to be allowed
    void showError(const QString &text);
    void setBusy(bool busy);

signals:
    void changed();
    void save();
    void discard();

private:
    enum Kind { Text, Switch, Choice, Serial, Output, Input }; // settings.Kind
    QWidget *group(const QJsonObject &g);
    QWidget *editor(const QJsonObject &field);
    void set(const QString &key, const QString &value);
    void refresh();

    QJsonObject about, saved, value;
    QWidget *tabs;
    QButtonGroup *tabGroup;
    QStackedWidget *pages;
    QLabel *message;
    QPushButton *saveButton, *discardButton;
    QString error, unknown; // unknown: lines of the file that stop the engine
    bool busy = false;
};
