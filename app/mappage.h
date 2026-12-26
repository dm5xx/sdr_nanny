// Receivers on the internet: the map, what was clicked or searched, and what is chosen.
#pragma once
#include <QJsonObject>
#include <QLineEdit>
#include <QPushButton>
#include <QTimer>

#include "widgets.h"
#include "worldmap.h"

class MapPage : public QWidget {
    Q_OBJECT
public:
    MapPage();
    void load(const QJsonObject &answer); // see printDirectory in devices.go
    void setChosen(const QString &kiwi, const QString &openwebrx); // the two settings
    static QString ownAddress(const QString &typed); // completed, or empty if it is none
    static QString antennaName(const Receiver &r, const QStringList &taken);

    WorldMap *map;

signals:
    void wanted(bool fresh);
    void changed(const QString &key, const QString &value);

protected:
    void showEvent(QShowEvent *) override;
    void hideEvent(QHideEvent *) override;

private:
    void ask(bool fresh);
    void filter();
    void fill(); // the panel
    QWidget *card(const Receiver &r);
    void add(const Receiver &r);
    void addOwn(const QString &kind);
    void remove(const QString &url);
    bool isChosen(const QString &url) const;

    QLineEdit *search, *own;
    QLabel *ownNote;
    QList<QPushButton *> kinds;
    QPushButton *reload;
    QLabel *status;
    QVBoxLayout *panel;
    QTimer again;
    QList<Receiver> all, shown, picked;
    QString kiwi, openwebrx;
};
